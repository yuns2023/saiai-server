package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeygenAndAddressPrintOnlyPublicData(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ network, env string }{
		{"arbitrum-one", "PAYER_EVM_KEY_FILE"},
		{"solana-mainnet", "PAYER_SOLANA_KEY_FILE"},
	} {
		path := filepath.Join(dir, tc.network+".key")
		var out bytes.Buffer
		if code, err := run(context.Background(), []string{"keygen", "--network", tc.network, "--out", path}, &out); err != nil || code != 0 {
			t.Fatalf("keygen: %d %v", code, err)
		}
		secret, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), strings.TrimSpace(string(secret))) {
			t.Fatal("keygen printed the secret")
		}
		t.Setenv(tc.env, path)
		var addr bytes.Buffer
		if _, err := run(context.Background(), []string{"address", "--network", tc.network}, &addr); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), strings.TrimSpace(addr.String())) {
			t.Fatalf("address %q not in keygen output %q", addr.String(), out.String())
		}
	}
	if code, err := run(context.Background(), []string{"bogus"}, &bytes.Buffer{}); err == nil || code != 2 {
		t.Fatal("unknown command accepted")
	}
}
