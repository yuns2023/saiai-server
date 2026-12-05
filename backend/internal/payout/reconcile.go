package payout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
)

// Reconcile is the read-only three-way check: requests ↔ ledger entries
// ↔ attempts ↔ hot wallet history on chain (including outgoing transfers
// that match no request). It never writes.
type Reconcile struct {
	Store  *Store
	Chains map[string]Chain
	Keys   []PayerKey // hot wallets to scan (active and retired keys)
	// EVMFromBlock: first block of the Transfer-log scan from the EVM hot
	// wallet (0 = the earliest attempt's receipt block, or skip when none).
	EVMFromBlock uint64
	// EVMFromBlockSet: --evm-from-block was given (0 is a valid start).
	EVMFromBlockSet bool
	Out             func(format string, args ...any)
	// Verifiers re-verify stored bytes; Trusted are the payer addresses of
	// the payer's configuration (network → addresses). Both required.
	Verifiers map[string]Verifier
	Trusted   map[string][]string
	// Incomplete counts checks that could not run (no RPC for a key, no
	// start block for the EVM outgoing scan); never reported as OK.
	Incomplete int
}

// Run returns the number of mismatches (errors = the check could not run).
func (r *Reconcile) Run(ctx context.Context) (int, error) {
	out := r.Out
	if out == nil {
		out = func(string, ...any) {}
	}
	n := 0
	bad := func(format string, args ...any) {
		n++
		out("MISMATCH "+format, args...)
	}
	if err := r.dbChecks(ctx, bad); err != nil {
		return n, err
	}
	if len(r.Keys) == 0 {
		r.Incomplete++
		out("INCOMPLETE no payer key rows and no trusted addresses: the hot wallet history was not checked")
	}
	for _, key := range r.Keys {
		c := r.Chains[key.Network]
		if c == nil {
			r.Incomplete++
			out("INCOMPLETE %s key %d: no RPC configured", key.Network, key.KeyVersion)
			continue
		}
		if err := r.chainChecks(ctx, c, key, bad, out); err != nil {
			return n, fmt.Errorf("%s key %d: %w", key.Network, key.KeyVersion, err)
		}
	}
	if n == 0 && r.Incomplete == 0 {
		out("OK no mismatches")
	}
	return n, nil
}

func (r *Reconcile) dbChecks(ctx context.Context, bad func(string, ...any)) error {
	db := r.Store.DB()
	checks := []struct {
		name string
		sql  string
	}{
		{"quota day committed_cents differs from its requests", `
			WITH s AS (SELECT COALESCE(claimed_quota_day, quota_day) AS day, SUM(amount_cents) AS cents
				FROM owner_payout_requests WHERE quota_state <> 'released' GROUP BY 1)
			SELECT COALESCE(q.day, s.day)::text || ' ledger=' || COALESCE(q.committed_cents, 0) || ' requests=' || COALESCE(s.cents, 0)
			FROM owner_payout_daily_quota q FULL JOIN s ON s.day = q.day
			WHERE COALESCE(q.committed_cents, 0) <> COALESCE(s.cents, 0)`},
		{"request payout entry differs", `
			SELECT '#' || r.id FROM owner_payout_requests r LEFT JOIN owner_earning_entries e ON e.id = r.payout_entry_id
			WHERE e.id IS NULL OR e.kind <> 'payout' OR e.owner_user_id <> r.owner_user_id OR e.amount <> -r.amount`},
		{"request refund entry differs", `
			SELECT '#' || r.id FROM owner_payout_requests r LEFT JOIN owner_earning_entries e ON e.id = r.refund_entry_id
			WHERE (r.status IN ('cancelled', 'refunded')) <> (e.id IS NOT NULL)
				OR (e.id IS NOT NULL AND (e.kind <> 'payout_refund' OR e.reverses_entry_id <> r.payout_entry_id OR e.amount <> r.amount))`},
		{"payout ledger entry without request", `
			SELECT 'entry ' || e.id FROM owner_earning_entries e
			WHERE e.kind = 'payout' AND NOT EXISTS (SELECT 1 FROM owner_payout_requests r WHERE r.payout_entry_id = e.id)`},
		{"paid request without its succeeded attempt", `
			SELECT '#' || r.id FROM owner_payout_requests r WHERE r.status = 'paid' AND NOT EXISTS (
				SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
				WHERE i.request_id = r.id AND a.state = 'succeeded' AND a.tx_id = r.final_tx_id)`},
		{"succeeded attempt on a request that is not paid, or two succeeded attempts", `
			SELECT '#' || i.request_id FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
			JOIN owner_payout_requests r ON r.id = i.request_id
			WHERE a.state = 'succeeded' GROUP BY i.request_id, r.status HAVING r.status <> 'paid' OR count(*) > 1`},
		{"refunded request with an attempt that is not failed", `
			SELECT '#' || r.id FROM owner_payout_requests r WHERE r.status = 'refunded' AND (
				NOT EXISTS (SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.request_id = r.id)
				OR EXISTS (SELECT 1 FROM owner_payout_attempts a JOIN owner_payout_intents i ON i.id = a.intent_id
					WHERE i.request_id = r.id AND a.state NOT IN ('failed', 'absent_proven')))`},
		{"EVM nonce shared by two intents with attempts", `
			SELECT i.sender || ' nonce ' || i.evm_nonce FROM owner_payout_intents i
			WHERE i.evm_nonce IS NOT NULL AND EXISTS (SELECT 1 FROM owner_payout_attempts a WHERE a.intent_id = i.id)
			GROUP BY i.sender, i.evm_nonce HAVING count(*) > 1`},
	}
	for _, c := range checks {
		rows, err := db.QueryContext(ctx, c.sql)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		for rows.Next() {
			var what string
			if err := rows.Scan(&what); err != nil {
				_ = rows.Close()
				return err
			}
			bad("%s: %s", c.name, what)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

type attemptRow struct {
	req    Request
	intent Intent
	att    Attempt
}

func (r *Reconcile) attemptsOf(ctx context.Context, key PayerKey) ([]attemptRow, error) {
	rows, err := r.Store.DB().QueryContext(ctx, `SELECT a.id, i.id, i.request_id FROM owner_payout_attempts a
		JOIN owner_payout_intents i ON i.id = a.intent_id WHERE i.network = $1 AND i.sender = $2 ORDER BY a.id`, key.Network, key.Address)
	if err != nil {
		return nil, err
	}
	type ids struct{ a, i, r int64 }
	var list []ids
	for rows.Next() {
		var x ids
		if err := rows.Scan(&x.a, &x.i, &x.r); err != nil {
			_ = rows.Close()
			return nil, err
		}
		list = append(list, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []attemptRow
	for _, x := range list {
		req, err := r.Store.Request(ctx, x.r)
		if err != nil {
			return nil, err
		}
		itn, err := scanIntent(r.Store.DB().QueryRowContext(ctx, `SELECT `+intentColumns+` FROM owner_payout_intents WHERE id = $1`, x.i).Scan)
		if err != nil {
			return nil, err
		}
		att, err := scanAttempt(r.Store.DB().QueryRowContext(ctx, `SELECT `+attemptColumns+` FROM owner_payout_attempts WHERE id = $1`, x.a).Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, attemptRow{*req, *itn, *att})
	}
	return out, nil
}

func (r *Reconcile) chainChecks(ctx context.Context, c Chain, key PayerKey, bad func(string, ...any), out func(string, ...any)) error {
	if ic, ok := c.(identityChecker); ok {
		if err := ic.CheckIdentity(ctx); err != nil {
			return fmt.Errorf("RPC identity check: %w", err)
		}
	}
	ns := &netState{name: key.Network, NetworkSetup: NetworkSetup{Trusted: r.Trusted[key.Network]}}
	if !ns.trusted(key.Address) {
		bad("%s key %d (%s) is not in the configured trusted payer addresses", key.Network, key.KeyVersion, key.Address)
	}
	verifier := r.Verifiers[key.Network]
	if verifier == nil {
		return errors.New("no verifier configured")
	}
	view, err := r.Store.WalletView(ctx, key)
	if err != nil {
		return err
	}
	ok, reason, err := c.CheckWallet(ctx, key, view)
	if err != nil {
		return err
	}
	if !ok {
		bad("%s hot wallet: %s", key.Network, reason)
	}
	rows, err := r.attemptsOf(ctx, key)
	if err != nil {
		return err
	}
	var earliest uint64
	byTx := map[string]attemptRow{}
	for _, row := range rows {
		v, verr := verifier.Verify(row.att.SignedTx, storedPlan(&row.req, &row.intent, &row.att))
		if verr != nil || v.TxID != row.att.TxID || !sameAddress(key.Network, v.Signer, row.intent.Sender) || !ns.trusted(v.Signer) {
			bad("%s attempt %s of #%d: stored bytes do not verify against the request and a trusted signer", key.Network, row.att.TxID, row.req.ID)
			continue
		}
		if key.Network == NetworkArbitrum {
			byTx[strings.ToLower(row.att.TxID)] = row
		}
		o, err := c.Outcome(ctx, row.req, row.intent, row.att)
		if err != nil {
			return err
		}
		if b, ok := o.Evidence["block_number"].(string); ok {
			if v, ok := parseHexBig(b); ok && v.IsUint64() && (earliest == 0 || v.Uint64() < earliest) {
				earliest = v.Uint64()
			}
		}
		switch row.att.State {
		case AttemptSucceeded:
			if o.Kind != OutcomeFinalExact {
				bad("%s attempt %s of #%d is succeeded in the ledger but the chain says %s", key.Network, row.att.TxID, row.req.ID, o.Kind)
			}
		case AttemptFailed:
			if o.Kind != OutcomeFinalFailed {
				bad("%s attempt %s of #%d is failed in the ledger but the chain says %s", key.Network, row.att.TxID, row.req.ID, o.Kind)
			}
		default:
			if o.Kind == OutcomeFinalExact || o.Kind == OutcomeFinalFailed || o.Kind == OutcomeFinalAnomalous {
				bad("%s attempt %s of #%d is %s in the ledger but final on chain (%s); the payer has not settled it", key.Network, row.att.TxID, row.req.ID, row.att.State, o.Kind)
			} else {
				out("INFO %s attempt %s of #%d (%s): chain says %s", key.Network, row.att.TxID, row.req.ID, row.att.State, o.Kind)
			}
		}
	}
	if ec, isEVM := c.(*EVMChain); isEVM {
		from := r.EVMFromBlock
		if !r.EVMFromBlockSet {
			// Without a start at or before the key's activation the scan
			// cannot cover the key's whole history.
			r.Incomplete++
			out("INCOMPLETE %s: pass --evm-from-block at or before the key's activation (nonce accounting was still checked)", key.Network)
			if earliest == 0 {
				return nil
			}
			from = earliest
		}
		to, err := ec.scanOutgoing(ctx, key, from, byTx, bad)
		if err != nil {
			return err
		}
		if from > to {
			r.Incomplete++
			out("INCOMPLETE %s key %d: start block %d is after the finalized head %d; nothing was scanned", key.Network, key.KeyVersion, from, to)
			return nil
		}
		out("COVERED %s key %d: outgoing Transfer logs in blocks %d..%d (finalized)", key.Network, key.KeyVersion, from, to)
		return nil
	}
	if sc, isSol := c.(*SolanaChain); isSol {
		n, oldest, minSlot, maxSlot := sc.LastWalk(key.Address)
		first, err := sc.FirstAvailableSlot(ctx)
		if err != nil {
			return err
		}
		if first != 0 {
			r.Incomplete++
			out("INCOMPLETE %s key %d: the RPC's history starts at slot %d (not archival); %d signatures seen", key.Network, key.KeyVersion, first, n)
			return nil
		}
		out("COVERED %s key %d: %d finalized wallet signatures in slots %d..%d, full history (oldest %s)", key.Network, key.KeyVersion, n, minSlot, maxSlot, oldest)
	}
	return nil
}

// scanOutgoing lists every whitelisted token Transfer FROM the hot wallet
// in [from, finalized] and requires each to be a succeeded attempt with
// the request's recipient and exact units.
func (c *EVMChain) scanOutgoing(ctx context.Context, key PayerKey, from uint64, byTx map[string]attemptRow, bad func(string, ...any)) (uint64, error) {
	fin, err := c.block(ctx, "finalized")
	if err != nil {
		return 0, err
	}
	finN, _ := parseHexBig(fin.Number)
	to := finN.Uint64()
	var contracts []string
	for _, a := range chain.MainnetAssets() {
		if string(a.Network) == NetworkArbitrum {
			contracts = append(contracts, a.Contract)
		}
	}
	step := uint64(50_000)
	for lo := from; lo <= to; {
		hi := lo + step - 1
		if hi > to {
			hi = to
		}
		raw, err := c.rpc.Call(ctx, "eth_getLogs", []any{map[string]any{
			"fromBlock": fmt.Sprintf("0x%x", lo), "toBlock": fmt.Sprintf("0x%x", hi), "address": contracts,
			"topics": []any{evmTransferTopic, "0x" + evmWord(key.Address)},
		}})
		if err != nil {
			if errors.Is(err, chain.ErrTooMuchData) && step > 1 {
				step /= 2
				continue
			}
			return 0, err
		}
		var logs []evmLog
		if err := json.Unmarshal(raw, &logs); err != nil {
			return 0, errors.New("payout: eth_getLogs: malformed response")
		}
		for _, l := range logs {
			if l.Removed || len(l.Topics) != 3 {
				continue
			}
			row, ok := byTx[strings.ToLower(l.TransactionHash)]
			amount, _ := parseHexBig(l.Data)
			switch {
			case !ok:
				bad("%s outgoing Transfer %s from the hot wallet matches no attempt", key.Network, l.TransactionHash)
			case row.att.State != AttemptSucceeded:
				bad("%s outgoing Transfer %s belongs to #%d whose attempt is %s", key.Network, l.TransactionHash, row.req.ID, row.att.State)
			case !strings.EqualFold(l.Topics[2], "0x"+evmWord(row.req.Address)) || !strings.EqualFold(l.Address, row.req.AssetContract) ||
				amount == nil || amount.Cmp(big.NewInt(row.req.AmountUnits)) != 0:
				bad("%s outgoing Transfer %s differs from #%d (recipient, token or amount)", key.Network, l.TransactionHash, row.req.ID)
			}
		}
		lo = hi + 1
	}
	return to, nil
}
