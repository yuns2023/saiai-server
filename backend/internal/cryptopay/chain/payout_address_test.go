package chain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
)

func TestEVMChecksumAddress(t *testing.T) {
	for _, want := range []string{
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359",
		"0xdbF03B407c01E7cD3CBea99509d93f8DDDC8C6FB",
		"0xD1220A0cf47c7B9Be7A2E6BA89F429762e7b9aDb",
	} {
		got, err := EVMChecksumAddress(want)
		if err != nil || got != want {
			t.Fatalf("EVMChecksumAddress(%s) = %s, %v", want, got, err)
		}
		if _, err := ParseEVMPayoutAddress(want); err != nil {
			t.Fatalf("ParseEVMPayoutAddress(%s): %v", want, err)
		}
	}
	if _, err := ParseEVMPayoutAddress("0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAeD"); !errors.Is(err, ErrEVMChecksum) {
		t.Fatalf("bad checksum accepted: %v", err)
	}
	if _, err := ParseEVMPayoutAddress("0X5AAEB6053F3E94C9B9A09F33669435E7EF1BEAED"); err == nil {
		t.Fatal("0X prefix accepted")
	}
}

func TestSolanaAccountReader(t *testing.T) {
	owner := "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	data := make([]byte, SolanaTokenAccountLen)
	data[108] = SolanaTokenAccountFrozen
	responses := map[string]any{
		owner: map[string]any{"context": map[string]any{"slot": 42}, "value": nil},
		SolanaSystemProgram: map[string]any{"context": map[string]any{"slot": 43}, "value": map[string]any{
			"data": []string{base64.StdEncoding.EncodeToString(data), "base64"}, "executable": false, "lamports": 7,
			"owner": SolanaTokenProgram, "rentEpoch": 0, "space": SolanaTokenAccountLen}},
		AssociatedTokenProgram: map[string]any{"context": map[string]any{"slot": 44}, "value": map[string]any{
			"data": []string{"AAAA", "base58"}, "executable": true, "lamports": 1, "owner": SolanaSystemProgram}},
		// Malformed responses are errors, never "no account".
		"Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB": map[string]any{},
		"9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin": map[string]any{"value": nil},
		"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA": map[string]any{"context": map[string]any{"slot": 45}, "value": map[string]any{
			"data": []string{"", "base64"}, "lamports": 1, "owner": SolanaSystemProgram}},
	}
	_, srv := newFakeRPC(t, func(method string, params json.RawMessage) (any, *RPCError) {
		var p []json.RawMessage
		if method != "getAccountInfo" || json.Unmarshal(params, &p) != nil || len(p) != 2 {
			return nil, &RPCError{Code: -32602, Message: "bad params"}
		}
		var addr string
		_ = json.Unmarshal(p[0], &addr)
		var opts map[string]string
		_ = json.Unmarshal(p[1], &opts)
		if opts["encoding"] != "base64" || opts["commitment"] != CommitmentConfirmed {
			return nil, &RPCError{Code: -32602, Message: "bad options"}
		}
		if r, ok := responses[addr]; ok {
			return r, nil
		}
		return nil, &RPCError{Code: -32000, Message: "down"}
	})
	r, err := NewSolanaAccountReader(RPCOptions{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	acct, err := r.GetAccount(ctx, owner, CommitmentConfirmed)
	if err != nil || acct != nil {
		t.Fatalf("missing account = %v, %v; want nil, nil", acct, err)
	}
	acct, err = r.GetAccount(ctx, SolanaSystemProgram, CommitmentConfirmed)
	if err != nil || acct == nil || acct.Owner != SolanaTokenProgram || acct.Lamports != 7 || acct.ContextSlot != 43 {
		t.Fatalf("account = %+v, %v", acct, err)
	}
	tok, err := ParseSolanaTokenAccount(acct.Data)
	if err != nil || tok.State != SolanaTokenAccountFrozen || tok.Mint != SolanaSystemProgram {
		t.Fatalf("token account = %+v, %v", tok, err)
	}
	if _, err := r.GetAccount(ctx, AssociatedTokenProgram, CommitmentConfirmed); err == nil {
		t.Fatal("non-base64 data accepted")
	}
	if _, err := r.GetAccount(ctx, "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", CommitmentConfirmed); err == nil {
		t.Fatal("an RPC error is never 'no account'")
	}
	for _, addr := range []string{"Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB", "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin", SolanaTokenProgram} {
		if acct, err := r.GetAccount(ctx, addr, CommitmentConfirmed); err == nil {
			t.Fatalf("malformed response for %s accepted: %+v", addr, acct)
		}
	}
	if _, err := r.GetAccount(ctx, "not-base58-0OIl", CommitmentConfirmed); err == nil {
		t.Fatal("invalid address accepted")
	}
	if _, err := ParseSolanaTokenAccount(make([]byte, 166)); err == nil {
		t.Fatal("token account with extensions accepted")
	}
}
