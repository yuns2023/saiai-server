package chain

import (
	"context"
	"encoding/json"
)

// RPC is the hardened JSON-RPC client (response id binding, size limit,
// errors without provider text or URL) exposed for read and broadcast
// helpers outside this package (the owner payout payer). It adds no
// behaviour of its own.
type RPC struct {
	c *rpcClient
}

// NewRPC builds a client. It makes no network request.
func NewRPC(opts RPCOptions) (*RPC, error) {
	c, err := newRPCClient(opts)
	if err != nil {
		return nil, err
	}
	return &RPC{c: c}, nil
}

// Call performs one JSON-RPC request and returns the raw result ("null"
// is returned as-is). Every error is a *RPCCallError.
func (r *RPC) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return r.c.call(ctx, method, params)
}

// IsJSONNull reports an absent or null JSON value.
func IsJSONNull(raw json.RawMessage) bool { return isJSONNull(raw) }
