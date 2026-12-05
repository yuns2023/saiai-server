package chain

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mr-tron/base58"
)

// Payout destination helpers (owner payouts): EIP-55 address checks and a
// read-only Solana account reader used to verify a destination wallet and
// its associated token account before the address can be saved.

// SolanaSystemProgram owns ordinary wallet accounts.
const SolanaSystemProgram = "11111111111111111111111111111111"

// EVMChecksumAddress returns the EIP-55 form of a 0x + 40 hex address.
func EVMChecksumAddress(addr string) (string, error) {
	lower, err := NormalizeEVMAddress(addr)
	if err != nil {
		return "", err
	}
	hexPart := lower[2:]
	hash := hex.EncodeToString(Keccak256([]byte(hexPart)))
	out := make([]byte, 0, 42)
	out = append(out, '0', 'x')
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if c >= 'a' && c <= 'f' && hash[i] >= '8' {
			c -= 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out), nil
}

// ErrEVMChecksum: a mixed-case EVM address whose case does not match EIP-55.
var ErrEVMChecksum = errors.New("chain: EVM address fails its EIP-55 checksum")

// ParseEVMPayoutAddress validates the ORIGINAL input: "0x" + 40 hex digits;
// when the hex digits mix upper and lower case they must be exactly the
// EIP-55 form. Returns the checksummed address.
func ParseEVMPayoutAddress(input string) (string, error) {
	if len(input) != 42 || input[:2] != "0x" {
		return "", fmt.Errorf("chain: invalid EVM address %s", clip(input))
	}
	hexPart := input[2:]
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", fmt.Errorf("chain: invalid EVM address %s", clip(input))
	}
	checksummed, err := EVMChecksumAddress(input)
	if err != nil {
		return "", err
	}
	hasUpper := strings.ToLower(hexPart) != hexPart
	hasLower := strings.ToUpper(hexPart) != hexPart
	if hasUpper && hasLower && input != checksummed {
		return "", ErrEVMChecksum
	}
	return checksummed, nil
}

// SolanaAccount is one account as returned by getAccountInfo (base64 data).
type SolanaAccount struct {
	Owner       string
	Executable  bool
	Lamports    uint64
	Data        []byte
	ContextSlot uint64
}

// SolanaAccountReader reads accounts over JSON-RPC (read-only).
type SolanaAccountReader struct {
	rpc *rpcClient
}

// NewSolanaAccountReader builds a reader. It makes no network request.
func NewSolanaAccountReader(opts RPCOptions) (*SolanaAccountReader, error) {
	rpc, err := newRPCClient(opts)
	if err != nil {
		return nil, err
	}
	return &SolanaAccountReader{rpc: rpc}, nil
}

type rpcAccountInfo struct {
	Context *struct {
		Slot *uint64 `json:"slot"`
	} `json:"context"`
	Value json.RawMessage `json:"value"`
}

type rpcAccountValue struct {
	Data       []json.RawMessage `json:"data"`
	Executable *bool             `json:"executable"`
	Lamports   *uint64           `json:"lamports"`
	Owner      *string           `json:"owner"`
}

// strictJSONString decodes a JSON string; JSON null and other types are
// errors (a plain string target would turn null into "").
func strictJSONString(raw json.RawMessage) (string, bool) {
	var s *string
	if len(raw) == 0 || isJSONNull(raw) || json.Unmarshal(raw, &s) != nil || s == nil {
		return "", false
	}
	return *s, true
}

// GetAccount returns the account at address, or (nil, nil) when no account
// exists at that commitment. Every RPC failure is an error (never "no
// account").
func (r *SolanaAccountReader) GetAccount(ctx context.Context, address, commitment string) (*SolanaAccount, error) {
	if _, err := DecodeSolanaPubkey(address); err != nil {
		return nil, err
	}
	if err := validateCommitment(commitment); err != nil {
		return nil, err
	}
	raw, err := r.rpc.call(ctx, "getAccountInfo", []any{address, map[string]any{
		"encoding":   "base64",
		"commitment": commitment,
	}})
	if err != nil {
		return nil, err
	}
	return decodeSolanaAccountInfo(raw)
}

func decodeSolanaAccountInfo(raw json.RawMessage) (*SolanaAccount, error) {
	// Only a well-formed response with an explicit "value": null means "no
	// account"; a null / empty result or missing fields are errors (retry).
	if isJSONNull(raw) {
		return nil, errors.New("chain: getAccountInfo: null result")
	}
	var info rpcAccountInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("chain: getAccountInfo: %w", err)
	}
	if info.Context == nil || info.Context.Slot == nil || len(info.Value) == 0 {
		return nil, errors.New("chain: getAccountInfo: missing context or value")
	}
	if isJSONNull(info.Value) {
		return nil, nil
	}
	var v rpcAccountValue
	if err := json.Unmarshal(info.Value, &v); err != nil {
		return nil, fmt.Errorf("chain: getAccountInfo: %w", err)
	}
	if v.Executable == nil || v.Lamports == nil || v.Owner == nil {
		return nil, errors.New("chain: getAccountInfo: missing account fields")
	}
	// data must be exactly [<base64 string>, "base64"].
	if len(v.Data) != 2 {
		return nil, errors.New("chain: getAccountInfo: unexpected data encoding")
	}
	payload, ok := strictJSONString(v.Data[0])
	encoding, ok2 := strictJSONString(v.Data[1])
	if !ok || !ok2 || encoding != "base64" {
		return nil, errors.New("chain: getAccountInfo: unexpected data encoding")
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, errors.New("chain: getAccountInfo: invalid base64 data")
	}
	if _, err := DecodeSolanaPubkey(*v.Owner); err != nil {
		return nil, errors.New("chain: getAccountInfo: invalid owner")
	}
	return &SolanaAccount{Owner: *v.Owner, Executable: *v.Executable, Lamports: *v.Lamports, Data: data, ContextSlot: *info.Context.Slot}, nil
}

// SolanaTokenAccountLen is the size of a classic SPL Token account.
const SolanaTokenAccountLen = 165

// SolanaTokenAccountState values (byte 108 of the account).
const (
	SolanaTokenAccountUninitialized = 0
	SolanaTokenAccountInitialized   = 1
	SolanaTokenAccountFrozen        = 2
)

// SolanaTokenAccount is the decoded classic SPL Token account layout.
type SolanaTokenAccount struct {
	Mint   string
	Owner  string
	Amount uint64
	State  byte
}

// ParseSolanaTokenAccount decodes a classic SPL Token account, exactly 165
// bytes, validated like spl-token's Account::unpack: mint [0,32), owner
// [32,64), amount [64,72), delegate COption<Pubkey> (u32 tag at 72), state
// byte at 108 (0 uninitialized, 1 initialized, 2 frozen), is_native
// COption<u64> (tag at 109), delegated_amount [121,129), close_authority
// COption<Pubkey> (tag at 129). A COption tag other than 0 or 1, or an
// unknown state, is an error.
func ParseSolanaTokenAccount(data []byte) (*SolanaTokenAccount, error) {
	if len(data) != SolanaTokenAccountLen {
		return nil, fmt.Errorf("chain: token account has %d bytes, want %d", len(data), SolanaTokenAccountLen)
	}
	for _, off := range []int{72, 109, 129} {
		if tag := binary.LittleEndian.Uint32(data[off : off+4]); tag > 1 {
			return nil, fmt.Errorf("chain: token account option tag %d at offset %d", tag, off)
		}
	}
	if data[108] > SolanaTokenAccountFrozen {
		return nil, fmt.Errorf("chain: token account state %d", data[108])
	}
	return &SolanaTokenAccount{
		Mint:   base58.Encode(data[0:32]),
		Owner:  base58.Encode(data[32:64]),
		Amount: binary.LittleEndian.Uint64(data[64:72]),
		State:  data[108],
	}, nil
}
