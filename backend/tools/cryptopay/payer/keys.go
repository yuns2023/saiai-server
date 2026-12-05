// Package payer holds the hot-wallet side of the owner payout payer:
// secret file loading, key generation, transaction building and signing,
// and the independent decode-and-compare of every signed transaction.
// The state machine and database live in internal/payout.
//
// Keys: one Arbitrum secp256k1 key and one Solana Ed25519 key, each
// generated independently from crypto/rand (never derived from any
// mnemonic) and stored as one hex line in a read-only file. The key bytes
// never appear in logs, errors, argv, environment or the database.
package payer

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/mr-tron/base58"

	"github.com/Wei-Shaw/sub2api/internal/payout"
)

// maxSecretFileBytes bounds every secret file read.
const maxSecretFileBytes = 4096

// ReadSecretFile reads a small secret file that must be a regular file
// (not a symlink), mode 0400 or 0600, owned by the process uid. Errors
// never include the content.
func ReadSecretFile(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("payer: secret file path is empty")
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, fmt.Errorf("payer: cannot open secret file %s (must exist and not be a symlink)", path)
	}
	defer func() { _ = f.Close() }()
	if err := checkSecretFile(f); err != nil {
		return nil, fmt.Errorf("payer: secret file %s: %w", path, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSecretFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("payer: cannot read secret file %s", path)
	}
	if len(data) > maxSecretFileBytes {
		return nil, fmt.Errorf("payer: secret file %s is too large", path)
	}
	return data, nil
}

// decodeHexSecret decodes one hex line of exactly n bytes. The error text
// is fixed (encoding/hex errors would quote the offending character).
func decodeHexSecret(data []byte, n int) ([]byte, error) {
	s := bytes.TrimSpace(data) // a sub-slice: no copy of the secret
	if len(s) != 2*n {
		return nil, fmt.Errorf("payer: key file must hold exactly %d hex characters", 2*n)
	}
	out := make([]byte, n)
	if _, err := hex.Decode(out, s); err != nil {
		wipe(out)
		return nil, errors.New("payer: key file is not valid hex")
	}
	return out, nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// EVMKey is a loaded Arbitrum hot wallet key. It has no exported fields
// and prints as [redacted].
type EVMKey struct {
	priv    *ecdsa.PrivateKey
	address string // lowercase 0x
}

// String / GoString / Format redact on value and pointer receivers alike.
func (k EVMKey) String() string             { return "[redacted EVM key " + k.address + "]" }
func (k EVMKey) GoString() string           { return k.String() }
func (k EVMKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }

// Address returns the lowercase 0x address.
func (k *EVMKey) Address() string { return k.address }

// SolanaKey is a loaded Solana hot wallet key.
type SolanaKey struct {
	priv    ed25519.PrivateKey
	address string // base58
}

func (k SolanaKey) String() string             { return "[redacted Solana key " + k.address + "]" }
func (k SolanaKey) GoString() string           { return k.String() }
func (k SolanaKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }

// Address returns the base58 public key.
func (k *SolanaKey) Address() string { return k.address }

func parseEVMKey(data []byte) (*EVMKey, error) {
	raw, err := decodeHexSecret(data, 32)
	if err != nil {
		return nil, err
	}
	defer wipe(raw)
	priv, err := crypto.ToECDSA(raw)
	if err != nil {
		return nil, errors.New("payer: EVM key is not a valid secp256k1 private key")
	}
	return &EVMKey{priv: priv, address: strings.ToLower(crypto.PubkeyToAddress(priv.PublicKey).Hex())}, nil
}

func parseSolanaKey(data []byte) (*SolanaKey, error) {
	seed, err := decodeHexSecret(data, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	defer wipe(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	return &SolanaKey{priv: priv, address: base58.Encode(priv[ed25519.SeedSize:])}, nil
}

// LoadEVMKey reads an Arbitrum key file.
func LoadEVMKey(path string) (*EVMKey, error) {
	data, err := ReadSecretFile(path)
	if err != nil {
		return nil, err
	}
	defer wipe(data)
	return parseEVMKey(data)
}

// LoadSolanaKey reads a Solana key file.
func LoadSolanaKey(path string) (*SolanaKey, error) {
	data, err := ReadSecretFile(path)
	if err != nil {
		return nil, err
	}
	defer wipe(data)
	return parseSolanaKey(data)
}

// Keygen writes a new random key for network to path (created exclusively,
// mode 0400) and returns the public address. It refuses to overwrite.
func Keygen(network, path string) (string, error) {
	var secret []byte
	var address string
	switch network {
	case payout.NetworkArbitrum:
		priv, err := crypto.GenerateKey()
		if err != nil {
			return "", errors.New("payer: key generation failed")
		}
		secret = crypto.FromECDSA(priv)
		address = strings.ToLower(crypto.PubkeyToAddress(priv.PublicKey).Hex())
	case payout.NetworkSolana:
		seed := make([]byte, ed25519.SeedSize)
		if _, err := io.ReadFull(rand.Reader, seed); err != nil {
			return "", errors.New("payer: key generation failed")
		}
		secret = seed
		address = base58.Encode(ed25519.NewKeyFromSeed(seed)[ed25519.SeedSize:])
	default:
		return "", fmt.Errorf("payer: unknown network %q", network)
	}
	defer wipe(secret)
	line := make([]byte, hex.EncodedLen(len(secret))+1)
	hex.Encode(line, secret)
	line[len(line)-1] = '\n'
	defer wipe(line)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return "", fmt.Errorf("payer: cannot create %s (it must not exist yet)", path)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", errors.New("payer: writing the key file failed")
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", errors.New("payer: syncing the key file failed")
	}
	if err := f.Close(); err != nil {
		return "", errors.New("payer: closing the key file failed")
	}
	// Re-read through the same checks the payer uses at start.
	switch network {
	case payout.NetworkArbitrum:
		k, err := LoadEVMKey(path)
		if err != nil || k.Address() != address {
			return "", errors.New("payer: the written key file does not load back")
		}
	default:
		k, err := LoadSolanaKey(path)
		if err != nil || k.Address() != address {
			return "", errors.New("payer: the written key file does not load back")
		}
	}
	return address, nil
}
