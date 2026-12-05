package payer

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	solana "github.com/gagliardetto/solana-go"
	computebudget "github.com/gagliardetto/solana-go/programs/compute-budget"
	"github.com/gagliardetto/solana-go/programs/token"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/payout"
)

var arbitrumChainID = big.NewInt(payout.ArbitrumChainID)

// EVMSigner signs Arbitrum One ERC-20 transfers with the hot wallet key.
type EVMSigner struct {
	key        *EVMKey
	keyVersion int
}

// NewEVMSigner binds a loaded key to its key_version.
func NewEVMSigner(k *EVMKey, keyVersion int) *EVMSigner {
	return &EVMSigner{key: k, keyVersion: keyVersion}
}

// Key implements payout.Signer.
func (s *EVMSigner) Key() payout.PayerKey {
	return payout.PayerKey{Network: payout.NetworkArbitrum, Address: s.key.address, KeyVersion: s.keyVersion}
}

// Unsigned implements payout.Signer (not used on EVM).
func (s *EVMSigner) Unsigned(payout.TxPlan) ([]byte, error) { return nil, nil }

func evmCalldata(recipient string, amount uint64) []byte {
	d := make([]byte, 0, 68)
	d = append(d, 0xa9, 0x05, 0x9c, 0xbb)
	d = append(d, common.LeftPadBytes(common.HexToAddress(recipient).Bytes(), 32)...)
	d = append(d, common.LeftPadBytes(new(big.Int).SetUint64(amount).Bytes(), 32)...)
	return d
}

// Sign implements payout.Signer: an EIP-1559 transaction to the token
// contract calling transfer(recipient, amount), value 0, chain id 42161.
func (s *EVMSigner) Sign(p payout.TxPlan) ([]byte, error) {
	if p.Network != payout.NetworkArbitrum || p.Sender != s.key.address || p.ChainID != payout.ArbitrumChainID ||
		p.MaxFeePerGas == nil || p.MaxPriorityFeePerGas == nil || p.AmountUnits == 0 ||
		!common.IsHexAddress(p.Contract) || !common.IsHexAddress(p.Recipient) {
		return nil, errors.New("payer: EVM plan is incomplete or not for this key")
	}
	to := common.HexToAddress(p.Contract)
	tx := types.NewTx(&types.DynamicFeeTx{
		ChainID:   new(big.Int).Set(arbitrumChainID),
		Nonce:     p.Nonce,
		GasTipCap: new(big.Int).Set(p.MaxPriorityFeePerGas),
		GasFeeCap: new(big.Int).Set(p.MaxFeePerGas),
		Gas:       p.GasLimit,
		To:        &to,
		Value:     new(big.Int),
		Data:      evmCalldata(p.Recipient, p.AmountUnits),
	})
	signed, err := types.SignTx(tx, types.NewLondonSigner(arbitrumChainID), s.key.priv)
	if err != nil {
		return nil, errors.New("payer: EVM signing failed")
	}
	return signed.MarshalBinary()
}

// SolanaSigner signs Solana transferChecked payouts with the hot wallet key.
type SolanaSigner struct {
	key        *SolanaKey
	keyVersion int
}

// NewSolanaSigner binds a loaded key to its key_version.
func NewSolanaSigner(k *SolanaKey, keyVersion int) *SolanaSigner {
	return &SolanaSigner{key: k, keyVersion: keyVersion}
}

// Key implements payout.Signer.
func (s *SolanaSigner) Key() payout.PayerKey {
	return payout.PayerKey{Network: payout.NetworkSolana, Address: s.key.address, KeyVersion: s.keyVersion}
}

func pubkey(s string) (solana.PublicKey, error) {
	b, err := chain.DecodeSolanaPubkey(s)
	if err != nil {
		return solana.PublicKey{}, err
	}
	return solana.PublicKeyFromBytes(b), nil
}

// buildSolana compiles: SetComputeUnitLimit, SetComputeUnitPrice,
// transferChecked(hot ATA → destination ATA, mint, owner = hot wallet),
// fee payer = hot wallet, recent blockhash = plan.Blockhash.
func (s *SolanaSigner) buildSolana(p payout.TxPlan) (*solana.Transaction, error) {
	if p.Network != payout.NetworkSolana || p.Sender != s.key.address || p.AmountUnits == 0 || p.Blockhash == "" ||
		p.TokenProgram != chain.SolanaTokenProgram || p.ComputeUnitLimit == 0 {
		return nil, errors.New("payer: Solana plan is incomplete or not for this key")
	}
	owner, err := pubkey(p.Sender)
	if err != nil {
		return nil, err
	}
	src, err := pubkey(p.SourceTokenAccount)
	if err != nil {
		return nil, err
	}
	dst, err := pubkey(p.Recipient)
	if err != nil {
		return nil, err
	}
	mint, err := pubkey(p.Contract)
	if err != nil {
		return nil, err
	}
	bh, err := pubkey(p.Blockhash)
	if err != nil {
		return nil, err
	}
	xfer, err := token.NewTransferCheckedInstruction(p.AmountUnits, 6, src, mint, dst, owner, nil).ValidateAndBuild()
	if err != nil {
		return nil, err
	}
	ixs := []solana.Instruction{
		computebudget.NewSetComputeUnitLimitInstruction(p.ComputeUnitLimit).Build(),
		computebudget.NewSetComputeUnitPriceInstruction(p.ComputeUnitPrice).Build(),
		xfer,
	}
	return solana.NewTransaction(ixs, solana.Hash(bh), solana.TransactionPayer(owner))
}

// Unsigned implements payout.Signer: the wire transaction with a zero
// signature (simulation only; it can never land).
func (s *SolanaSigner) Unsigned(p payout.TxPlan) ([]byte, error) {
	tx, err := s.buildSolana(p)
	if err != nil {
		return nil, err
	}
	tx.Signatures = make([]solana.Signature, len(tx.Message.Signers()))
	return tx.MarshalBinary()
}

// Sign implements payout.Signer.
func (s *SolanaSigner) Sign(p payout.TxPlan) ([]byte, error) {
	tx, err := s.buildSolana(p)
	if err != nil {
		return nil, err
	}
	owner, _ := pubkey(p.Sender)
	priv := solana.PrivateKey(s.key.priv)
	if _, err := tx.Sign(func(k solana.PublicKey) *solana.PrivateKey {
		if k.Equals(owner) {
			return &priv
		}
		return nil
	}); err != nil {
		return nil, errors.New("payer: Solana signing failed")
	}
	return tx.MarshalBinary()
}
