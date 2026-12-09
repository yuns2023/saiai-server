// Command cryptopay-payer is the owner payout payer (号主提现 BE-2): a
// separate process (no HTTP listener) that signs and broadcasts stablecoin
// payouts from a small hot wallet, verifies finality and settles requests.
// It shares the gateway's Postgres; the hot wallet key files are mounted
// into this process only. See internal/payout for the state machine.
//
//	run           the payer loop (default)
//	keygen        write a new random key file (0400) and print its address
//	address       print the address of the configured key file
//	install-key   register the key's public address as the active payer key
//	retire-key    retire the active payer key (no request in flight)
//	status        print gates, in-flight requests and attempts (read-only)
//	reconcile     read-only orders ↔ ledger ↔ hot wallet history check
//	freeze        freeze a network
//	unfreeze      re-run the wallet check and lift a freeze
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/chain"
	"github.com/Wei-Shaw/sub2api/internal/payout"
	"github.com/Wei-Shaw/sub2api/tools/cryptopay/payer"
)

const usage = `cryptopay-payer <command> [flags]

  run                                    payer loop (default command)
  keygen      --network N --out FILE     new random key file (0400); prints the address only
  address     --network N                address of the key file in $PAYER_<NET>_KEY_FILE
  install-key --network N --key-version V --expect-address A
  retire-key  --network N --key-version V
  status
  reconcile   [--evm-from-block B]       exit 1 on any mismatch, 3 when incomplete
  freeze      --network N --reason TEXT
  unfreeze    --network N --confirm N

N = arbitrum-one | solana-mainnet.

Environment (values are never printed):
  DATABASE_HOST DATABASE_PORT DATABASE_USER DATABASE_DBNAME DATABASE_SSLMODE
  DATABASE_PASSWORD or DATABASE_PASSWORD_FILE         same database as the gateway
  PAYER_EVM_RPC_URL (else CRYPTO_PAY_EVM_RPC_URL)     Arbitrum One JSON-RPC
  PAYER_SOLANA_RPC_URL (else CRYPTO_PAY_SOLANA_RPC_URL)
  PAYER_EVM_KEY_FILE  PAYER_EVM_EXPECTED_ADDRESS  PAYER_EVM_KEY_VERSION
  PAYER_SOLANA_KEY_FILE  PAYER_SOLANA_EXPECTED_ADDRESS  PAYER_SOLANA_KEY_VERSION
  PAYER_TELEGRAM_BOT_TOKEN_FILE  PAYER_TELEGRAM_CHAT_ID
  PAYER_POLL_INTERVAL (15s)  PAYER_EVM_DAILY_MAX_TX (30)  PAYER_SOLANA_DAILY_MAX_TX (50)
  (no principal cap: the hot wallet balance is the ceiling; requests above the
   admin approval threshold are paid only after an administrator approved them)
  PAYER_EVM_TRUSTED_ADDRESSES / PAYER_SOLANA_TRUSTED_ADDRESSES   retired payer keys (comma separated)
Secret files: regular file, mode 0400 or 0600, owned by the process user.
`

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	log.SetPrefix("cryptopay-payer ")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	code, err := run(ctx, os.Args[1:], os.Stdout)
	if err != nil {
		log.Printf("error: %v", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(ctx context.Context, args []string, out io.Writer) (int, error) {
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "run":
		return 0, cmdRun(ctx)
	case "keygen":
		return 0, cmdKeygen(args, out)
	case "address":
		return 0, cmdAddress(args, out)
	case "install-key":
		return 0, cmdInstallKey(ctx, args, out)
	case "retire-key":
		return 0, cmdRetireKey(ctx, args, out)
	case "status":
		return 0, cmdStatus(ctx, out)
	case "reconcile":
		return cmdReconcile(ctx, args, out)
	case "freeze":
		return 0, cmdFreeze(ctx, args, out)
	case "unfreeze":
		return 0, cmdUnfreeze(ctx, args, out)
	case "help", "-h", "--help":
		_, _ = io.WriteString(out, usage)
		return 0, nil
	}
	_, _ = io.WriteString(out, usage)
	return 2, fmt.Errorf("unknown command %q", cmd)
}

// ------------------------------------------------------------ config --

func env(name string) string { return strings.TrimSpace(os.Getenv(name)) }

func netPrefix(network string) (string, error) {
	switch network {
	case payout.NetworkArbitrum:
		return "PAYER_EVM_", nil
	case payout.NetworkSolana:
		return "PAYER_SOLANA_", nil
	}
	return "", fmt.Errorf("unknown network %q (arbitrum-one | solana-mainnet)", network)
}

func rpcURL(network string) string {
	if network == payout.NetworkArbitrum {
		if v := env("PAYER_EVM_RPC_URL"); v != "" {
			return v
		}
		return env("CRYPTO_PAY_EVM_RPC_URL")
	}
	if v := env("PAYER_SOLANA_RPC_URL"); v != "" {
		return v
	}
	return env("CRYPTO_PAY_SOLANA_RPC_URL")
}

func dsnQuote(v string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `'`, `\'`) + "'"
}

// openDB connects with the gateway's DATABASE_* variables; the password
// may come from DATABASE_PASSWORD_FILE instead of DATABASE_PASSWORD.
func openDB(ctx context.Context) (*sql.DB, error) {
	password := os.Getenv("DATABASE_PASSWORD")
	if f := env("DATABASE_PASSWORD_FILE"); f != "" {
		b, err := payer.ReadSecretFile(f)
		if err != nil {
			return nil, err
		}
		password = strings.TrimRight(string(b), "\r\n")
	}
	host, port, user, name, ssl := env("DATABASE_HOST"), env("DATABASE_PORT"), env("DATABASE_USER"), env("DATABASE_DBNAME"), env("DATABASE_SSLMODE")
	if host == "" || user == "" || name == "" {
		return nil, errors.New("DATABASE_HOST, DATABASE_USER and DATABASE_DBNAME are required")
	}
	if port == "" {
		port = "5432"
	}
	if ssl == "" {
		ssl = "disable"
	}
	parts := []string{"host=" + dsnQuote(host), "port=" + dsnQuote(port), "user=" + dsnQuote(user), "dbname=" + dsnQuote(name),
		"sslmode=" + dsnQuote(ssl), "application_name='cryptopay-payer'", "TimeZone=UTC"}
	if password != "" {
		parts = append(parts, "password="+dsnQuote(password))
	}
	db, err := sql.Open("postgres", strings.Join(parts, " "))
	if err != nil {
		return nil, errors.New("database configuration is invalid")
	}
	db.SetMaxOpenConns(6)
	db.SetMaxIdleConns(3)
	db.SetConnMaxLifetime(30 * time.Minute)
	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		_ = db.Close()
		return nil, errors.New("cannot connect to the database")
	}
	return db, nil
}

func buildChain(network string) (payout.Chain, error) {
	url := rpcURL(network)
	if url == "" {
		return nil, nil
	}
	opts := chain.RPCOptions{URL: url, Timeout: 20 * time.Second}
	if network == payout.NetworkArbitrum {
		return payout.NewEVMChain(opts)
	}
	return payout.NewSolanaChain(opts)
}

func envInt(name string, def, lo, hi int) (int, error) {
	v := env(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be an integer in [%d, %d]", name, lo, hi)
	}
	return n, nil
}

// trustedAddresses is the payer's own list of addresses whose signatures
// may be settled: PAYER_<NET>_EXPECTED_ADDRESS (the current key, even when
// its file is not mounted) plus PAYER_<NET>_TRUSTED_ADDRESSES (retired
// keys, comma separated). Invalid entries are an error.
func trustedAddresses(network string) ([]string, error) {
	prefix, err := netPrefix(network)
	if err != nil {
		return nil, err
	}
	var out []string
	add := func(a string) error {
		a = strings.TrimSpace(a)
		if a == "" {
			return nil
		}
		if network == payout.NetworkArbitrum {
			n, err := chain.NormalizeEVMAddress(a)
			if err != nil {
				return fmt.Errorf("%sTRUSTED_ADDRESSES / EXPECTED_ADDRESS: invalid EVM address", prefix)
			}
			out = append(out, n)
			return nil
		}
		if _, err := chain.DecodeSolanaPubkey(a); err != nil {
			return fmt.Errorf("%sTRUSTED_ADDRESSES / EXPECTED_ADDRESS: invalid Solana address", prefix)
		}
		out = append(out, a)
		return nil
	}
	if err := add(env(prefix + "EXPECTED_ADDRESS")); err != nil {
		return nil, err
	}
	for _, a := range strings.Split(env(prefix+"TRUSTED_ADDRESSES"), ",") {
		if err := add(a); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func verifierFor(network string) payout.Verifier {
	if network == payout.NetworkArbitrum {
		return payer.EVMVerifier{}
	}
	return payer.SolanaVerifier{}
}

// loadSigner loads the key file of a network and checks it against the
// configured expected address and key version. It returns a nil signer
// and the reason when the network must stay disabled.
func loadSigner(network string) (payout.Signer, payout.Verifier, string) {
	prefix, _ := netPrefix(network)
	path := env(prefix + "KEY_FILE")
	if path == "" {
		return nil, nil, prefix + "KEY_FILE is not set"
	}
	expected := env(prefix + "EXPECTED_ADDRESS")
	version, err := envInt(prefix+"KEY_VERSION", 0, 1, 1<<30)
	if err != nil || version == 0 {
		return nil, nil, prefix + "KEY_VERSION must be set to the installed key version"
	}
	switch network {
	case payout.NetworkArbitrum:
		k, err := payer.LoadEVMKey(path)
		if err != nil {
			return nil, nil, "key file unusable: " + err.Error()
		}
		if !strings.EqualFold(expected, k.Address()) {
			return nil, nil, "key file address differs from " + prefix + "EXPECTED_ADDRESS"
		}
		return payer.NewEVMSigner(k, version), payer.EVMVerifier{}, ""
	default:
		k, err := payer.LoadSolanaKey(path)
		if err != nil {
			return nil, nil, "key file unusable: " + err.Error()
		}
		if expected != k.Address() {
			return nil, nil, "key file address differs from " + prefix + "EXPECTED_ADDRESS"
		}
		return payer.NewSolanaSigner(k, version), payer.SolanaVerifier{}, ""
	}
}

// --------------------------------------------------------------- run --

func cmdRun(ctx context.Context) error {
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	store := payout.NewStore(db)
	// Exactly one payer process: a session advisory lock held on its own
	// connection for the life of the process. Lost lock → stop and exit.
	single, err := store.AcquireSingleton(ctx, 5*time.Second)
	if err != nil {
		return err
	}
	defer single.Release()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-single.Lost():
			log.Printf("payer singleton lock lost (database connection); stopping")
			cancel()
		case <-ctx.Done():
		}
	}()
	evmMax, err := envInt("PAYER_EVM_DAILY_MAX_TX", 30, 1, 200)
	if err != nil {
		return err
	}
	solMax, err := envInt("PAYER_SOLANA_DAILY_MAX_TX", 50, 1, 200)
	if err != nil {
		return err
	}
	nets := map[string]payout.NetworkSetup{}
	for _, network := range []string{payout.NetworkArbitrum, payout.NetworkSolana} {
		c, err := buildChain(network)
		if err != nil {
			return fmt.Errorf("%s RPC configuration is invalid", network)
		}
		if c == nil {
			log.Printf("%s: no RPC URL configured; network not handled (kept paused)", network)
			if _, err := store.SyncPause(ctx, network, true); err != nil {
				return err
			}
			continue
		}
		// The idle balance check reads USDT: the only payout asset owners can
		// choose (service.OwnerPayoutOfferedAssets) and the only coin the hot
		// wallets are funded with.
		setup := payout.NetworkSetup{Chain: c, LowToken: big.NewInt(50_000_000), BalanceAsset: "USDT"}
		if network == payout.NetworkArbitrum {
			setup.MaxTxFee, setup.MaxDailyAttempts, setup.FeeAsset = payout.EVMMaxTxFeeWei, evmMax, "ETH"
			setup.LowNative = big.NewInt(300_000_000_000_000) // 0.0003 ETH
		} else {
			setup.MaxTxFee = payout.SolanaMaxTxFeeLamports(payout.SolanaComputeUnitLimit, payout.SolanaMaxCUPrice)
			setup.MaxDailyAttempts, setup.FeeAsset = solMax, "SOL"
			setup.LowNative = big.NewInt(5_000_000) // 0.005 SOL
		}
		setup.Signer, setup.Verifier, setup.DisabledReason = loadSigner(network)
		// Verification of stored bytes never needs the key: always on.
		setup.Verifier = verifierFor(network)
		if setup.Trusted, err = trustedAddresses(network); err != nil {
			return err
		}
		if len(setup.Trusted) == 0 {
			log.Printf("%s: no trusted payer addresses configured; in-flight requests will not settle", network)
		}
		if setup.Signer != nil {
			log.Printf("%s: payer key loaded (%s, key_version %d)", network, setup.Signer.Key().Address, setup.Signer.Key().KeyVersion)
		} else {
			log.Printf("%s: signing disabled: %s", network, setup.DisabledReason)
		}
		nets[network] = setup
	}
	var sender payout.Sender
	if tf := env("PAYER_TELEGRAM_BOT_TOKEN_FILE"); tf != "" {
		tok, err := payer.ReadSecretFile(tf)
		if err != nil {
			return err
		}
		chat := env("PAYER_TELEGRAM_CHAT_ID")
		if chat == "" {
			return errors.New("PAYER_TELEGRAM_CHAT_ID is required with PAYER_TELEGRAM_BOT_TOKEN_FILE")
		}
		sender = payout.NewTelegramSender(string(tok), chat, nil, "")
	} else {
		log.Printf("telegram: not configured; notifications are logged only")
	}
	poll := 15 * time.Second
	if v := env("PAYER_POLL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Second || d > 10*time.Minute {
			return errors.New("PAYER_POLL_INTERVAL must be a duration in [5s, 10m]")
		}
		poll = d
	}
	notifier := payout.NewNotifier(sender, log.Printf)
	// Alerts and events go out from a bounded queue: a slow or failing
	// Telegram never holds up a payout round. (The durable request notices
	// are sent and recorded by the engine itself.)
	notifier.StartAsync(256)
	defer notifier.Flush(30 * time.Second)
	notifier.Alert(ctx, "started", "all", fmt.Sprintf("Payout payer started (%d networks)", len(nets)))
	// No principal caps since 2026-12-09 (user decision): the hot wallet
	// balance is the ceiling, and requests above the admin's approval
	// threshold reach this payer only after an approval. The former cap
	// variables are ignored (said once, so a stale deploy file is visible).
	for _, name := range []string{"PAYER_MAX_SINGLE_USD", "PAYER_MAX_DAILY_USD"} {
		if env(name) != "" {
			log.Printf("%s is set but no longer used (payout caps were removed; the approval threshold is an admin setting)", name)
		}
	}
	eng := payout.NewEngine(store, notifier, payout.Config{PollInterval: poll, SolanaStartupHold: 3 * time.Minute, Logf: log.Printf,
		Alive: single.Alive}, nets)
	eng.Run(ctx)
	if !single.Alive() {
		return errors.New("payer singleton lock lost; exited")
	}
	log.Printf("stopped")
	return nil
}

// -------------------------------------------------------------- keys --

func cmdKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	path := fs.String("out", "", "new key file (must not exist)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := netPrefix(*network); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("--out is required")
	}
	addr, err := payer.Keygen(*network, *path)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s payer key written to %s (mode 0400)\naddress: %s\n", *network, *path, addr)
	return nil
}

func keyAddress(network string) (string, error) {
	prefix, err := netPrefix(network)
	if err != nil {
		return "", err
	}
	path := env(prefix + "KEY_FILE")
	if network == payout.NetworkArbitrum {
		k, err := payer.LoadEVMKey(path)
		if err != nil {
			return "", err
		}
		return k.Address(), nil
	}
	k, err := payer.LoadSolanaKey(path)
	if err != nil {
		return "", err
	}
	return k.Address(), nil
}

func cmdAddress(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("address", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	addr, err := keyAddress(*network)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, addr)
	return nil
}

func cmdInstallKey(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("install-key", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	version := fs.Int("key-version", 0, "key version (> 0, new)")
	expect := fs.String("expect-address", "", "the address keygen printed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version <= 0 {
		return errors.New("--key-version must be > 0")
	}
	addr, err := keyAddress(*network)
	if err != nil {
		return err
	}
	if (*network == payout.NetworkArbitrum && !strings.EqualFold(addr, *expect)) || (*network == payout.NetworkSolana && addr != *expect) {
		return errors.New("the key file address differs from --expect-address")
	}
	c, err := buildChain(*network)
	if err != nil || c == nil {
		return errors.New("the network's RPC URL is not configured")
	}
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	nonce := int64(-1)
	if ec, ok := c.(*payout.EVMChain); ok {
		if err := ec.CheckChainID(ctx); err != nil {
			return err
		}
		l, p, f, err := ec.Nonces(ctx, addr)
		if err != nil {
			return err
		}
		if l != p || l != f {
			return fmt.Errorf("the key's nonce is not settled on chain (latest %d pending %d finalized %d)", l, p, f)
		}
		nonce = int64(l)
	} else if sc, ok := c.(*payout.SolanaChain); ok {
		if err := sc.CheckGenesis(ctx); err != nil {
			return err
		}
	}
	key := payout.PayerKey{Network: *network, Address: addr, KeyVersion: *version}
	if err := payout.NewStore(db).InstallKey(ctx, key, nonce); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "installed %s payer key version %d: %s (network paused until the payer syncs it)\n", *network, *version, addr)
	return nil
}

func cmdRetireKey(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("retire-key", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	version := fs.Int("key-version", 0, "active key version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := netPrefix(*network); err != nil {
		return err
	}
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := payout.NewStore(db).RetireKey(ctx, *network, *version); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "retired %s payer key version %d\n", *network, *version)
	return nil
}

// ------------------------------------------------------- status etc --

func cmdStatus(ctx context.Context, out io.Writer) error {
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	store := payout.NewStore(db)
	for _, network := range []string{payout.NetworkArbitrum, payout.NetworkSolana} {
		g, err := store.ReadGate(ctx, network)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "%s: enabled=%v paused=%v frozen=%v %v %q version=%d key=%s v%d sender_row=%v sender_frozen=%v\n",
			network, g.Enabled, g.Paused, g.Frozen, g.FrozenCodes, g.FrozenReason, g.StateVersion, g.ActiveKey, g.ActiveKeyVersion, g.SenderRow, g.SenderFrozen)
		r, err := store.Inflight(ctx, network)
		if err != nil {
			return err
		}
		if r == nil {
			continue
		}
		_, _ = fmt.Fprintf(out, "  in flight: %s (%s) reason=%q\n", payout.RequestLine(r.ID, r.Network, r.Asset, r.AmountCents, r.Address), r.Status, r.StatusReason)
		it, err := store.LiveIntent(ctx, r.ID)
		if err != nil || it == nil {
			continue
		}
		atts, err := store.Attempts(ctx, it.ID)
		if err != nil {
			return err
		}
		for _, a := range atts {
			_, _ = fmt.Fprintf(out, "  attempt %s state=%s broadcasts=%d\n", a.TxID, a.State, a.BroadcastCount)
		}
	}
	return nil
}

func cmdReconcile(ctx context.Context, args []string, out io.Writer) (int, error) {
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	from := fs.Uint64("evm-from-block", 0, "first Arbitrum block of the outgoing Transfer scan (default: earliest attempt)")
	if err := fs.Parse(args); err != nil {
		return 2, err
	}
	db, err := openDB(ctx)
	if err != nil {
		return 2, err
	}
	defer func() { _ = db.Close() }()
	store := payout.NewStore(db)
	keys, err := store.PayerKeys(ctx)
	if err != nil {
		return 2, err
	}
	fromSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "evm-from-block" {
			fromSet = true
		}
	})
	rec := &payout.Reconcile{Store: store, Chains: map[string]payout.Chain{}, EVMFromBlock: *from, EVMFromBlockSet: fromSet,
		Out:       func(f string, a ...any) { _, _ = fmt.Fprintf(out, f+"\n", a...) },
		Verifiers: map[string]payout.Verifier{}, Trusted: map[string][]string{}}
	for _, network := range []string{payout.NetworkArbitrum, payout.NetworkSolana} {
		rec.Verifiers[network] = verifierFor(network)
		t, err := trustedAddresses(network)
		if err != nil {
			return 2, err
		}
		rec.Trusted[network] = t
	}
	for _, network := range []string{payout.NetworkArbitrum, payout.NetworkSolana} {
		c, err := buildChain(network)
		if err != nil {
			return 2, fmt.Errorf("%s RPC configuration is invalid", network)
		}
		if c != nil {
			rec.Chains[network] = c
		}
	}
	for _, k := range keys {
		rec.Keys = append(rec.Keys, k.PayerKey)
	}
	// Trusted addresses from the configuration without a key row (e.g. the
	// database lost it) are scanned too.
	for network, list := range rec.Trusted {
		for _, a := range list {
			known := false
			for _, k := range rec.Keys {
				if k.Network == network && (k.Address == a || (network == payout.NetworkArbitrum && strings.EqualFold(k.Address, a))) {
					known = true
				}
			}
			if !known {
				_, _ = fmt.Fprintf(out, "NOTE %s trusted address %s has no payer key row; scanning it\n", network, a)
				rec.Keys = append(rec.Keys, payout.PayerKey{Network: network, Address: a})
			}
		}
	}
	n, err := rec.Run(ctx)
	if err != nil {
		return 2, err
	}
	if n > 0 {
		return 1, fmt.Errorf("%d mismatches", n)
	}
	if rec.Incomplete > 0 {
		return 3, fmt.Errorf("%d checks could not run (incomplete, not OK)", rec.Incomplete)
	}
	return 0, nil
}

func cmdFreeze(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("freeze", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	reason := fs.String("reason", "", "why")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := netPrefix(*network); err != nil {
		return err
	}
	if strings.TrimSpace(*reason) == "" {
		return errors.New("--reason is required")
	}
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := payout.NewStore(db).Freeze(ctx, *network, payout.FreezeOperator+": "+*reason, ""); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s frozen\n", *network)
	return nil
}

// cmdUnfreeze lifts a freeze only when the wallet history check passes
// against the active key (no manual nonce or ledger edit is offered).
func cmdUnfreeze(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("unfreeze", flag.ContinueOnError)
	network := fs.String("network", "", "arbitrum-one | solana-mainnet")
	confirm := fs.String("confirm", "", "repeat the network name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := netPrefix(*network); err != nil {
		return err
	}
	if *confirm != *network {
		return errors.New("--confirm must repeat the network name")
	}
	c, err := buildChain(*network)
	if err != nil || c == nil {
		return errors.New("the network's RPC URL is not configured")
	}
	db, err := openDB(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	store := payout.NewStore(db)
	g, err := store.ReadGate(ctx, *network)
	if err != nil {
		return err
	}
	if g.ActiveKey == "" {
		return errors.New("no active payer key")
	}
	if ic, ok := c.(interface{ CheckIdentity(context.Context) error }); ok {
		if err := ic.CheckIdentity(ctx); err != nil {
			return err
		}
	}
	key := payout.PayerKey{Network: *network, Address: g.ActiveKey, KeyVersion: g.ActiveKeyVersion}
	view, err := store.WalletView(ctx, key)
	if err != nil {
		return err
	}
	view.SenderFrozen = false // the check itself decides
	ok, reason, err := c.CheckWallet(ctx, key, view)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("wallet check still fails: " + reason)
	}
	sender := ""
	if *network == payout.NetworkArbitrum {
		sender = key.Address
	}
	if err := store.Unfreeze(ctx, *network, sender, g.StateVersion); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "%s unfrozen (still paused until the payer re-runs its start-up check)\n", *network)
	return nil
}
