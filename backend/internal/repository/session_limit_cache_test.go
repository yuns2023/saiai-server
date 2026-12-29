//go:build unit

package repository

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestSessionLimitCache_ScriptsAndEmptyInputs(t *testing.T) {
	ctx := context.Background()
	cache := &sessionLimitCache{defaultIdleTimeout: 5 * time.Minute}

	// Empty session UUID or empty account list short-circuit without hitting Redis.
	require.NoError(t, cache.TouchSession(ctx, 1, "", 15*time.Minute))
	require.NoError(t, cache.RemoveSession(ctx, 1, ""))

	retries, err := cache.GetOldestSessionRetryAfterBatch(ctx, nil, nil, nil)
	require.NoError(t, err)
	require.Empty(t, retries)

	retries, err = cache.GetOldestSessionRetryAfterBatch(ctx, []int64{}, nil, nil)
	require.NoError(t, err)
	require.Empty(t, retries)

	statuses, err := cache.GetAccountSessionStatusBatch(ctx, nil, nil, "sess-1")
	require.NoError(t, err)
	require.Empty(t, statuses)

	// New scripts are initialized and ready for preloading.
	require.NotNil(t, touchSessionScript)
	require.NotNil(t, getOldestSessionRetryAfterScript)
	require.NotNil(t, getAccountSessionStatusScript)
	require.NotEmpty(t, touchSessionScript.Hash())
	require.NotEmpty(t, getOldestSessionRetryAfterScript.Hash())
	require.NotEmpty(t, getAccountSessionStatusScript.Hash())
	require.True(t, isRedisNoScriptError(fmt.Errorf("NOSCRIPT No matching script. Please use EVAL.")))
	require.False(t, isRedisNoScriptError(fmt.Errorf("ERR timeout")))
}

func startFakeRedisRESPServer(t *testing.T, handler func(cmd []string) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				for {
					args, err := readRESPCommand(r)
					if err != nil {
						return
					}
					resp := handler(args)
					if _, err := c.Write([]byte(resp)); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func readRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		lenLine, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimRight(lenLine, "\r\n")
		length, err := strconv.Atoi(strings.TrimPrefix(lenLine, "$"))
		if err != nil {
			return nil, err
		}
		buf := make([]byte, length+2)
		if _, err := readFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:length]))
	}
	return args, nil
}

func readFull(r *bufio.Reader, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func TestSessionLimitCache_PipelineReloadsOnNoScriptAndPropagatesRealErrors(t *testing.T) {
	var mu sync.Mutex
	evalshaCalls := 0
	scriptLoadCalls := 0
	forceRealErr := false

	addr := startFakeRedisRESPServer(t, func(cmd []string) string {
		if len(cmd) == 0 {
			return "-ERR empty\r\n"
		}
		switch strings.ToUpper(cmd[0]) {
		case "HELLO":
			return "-ERR unknown command HELLO\r\n"
		case "PING":
			return "+PONG\r\n"
		case "SCRIPT":
			if len(cmd) >= 2 && strings.ToUpper(cmd[1]) == "LOAD" {
				mu.Lock()
				scriptLoadCalls++
				mu.Unlock()
				return fmt.Sprintf("$%d\r\n%s\r\n", len(getAccountSessionStatusScript.Hash()), getAccountSessionStatusScript.Hash())
			}
			return "+OK\r\n"
		case "EVALSHA":
			mu.Lock()
			evalshaCalls++
			call := evalshaCalls
			realErr := forceRealErr
			mu.Unlock()
			if realErr {
				return "-ERR redis backend failure\r\n"
			}
			if call == 1 {
				return "-NOSCRIPT No matching script. Please use EVAL.\r\n"
			}
			return "*2\r\n:3\r\n:1\r\n"
		default:
			return "+OK\r\n"
		}
	})

	rdb := redis.NewClient(&redis.Options{Addr: addr, Protocol: 2})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &sessionLimitCache{rdb: rdb, defaultIdleTimeout: 5 * time.Minute}

	ctx := context.Background()
	statuses, err := cache.GetAccountSessionStatusBatch(ctx, []int64{42}, map[int64]time.Duration{42: 15 * time.Minute}, "sess-xyz")
	require.NoError(t, err)
	require.Equal(t, 1, scriptLoadCalls, "NOSCRIPT must trigger script reload")
	require.Equal(t, 2, evalshaCalls, "pipeline must retry once after script reload")
	require.Equal(t, 3, statuses[42].Count)
	require.True(t, statuses[42].HasSession)

	// Non-NOSCRIPT error must be propagated rather than swallowed.
	mu.Lock()
	forceRealErr = true
	mu.Unlock()
	statuses, err = cache.GetAccountSessionStatusBatch(ctx, []int64{42}, map[int64]time.Duration{42: 15 * time.Minute}, "sess-xyz")
	require.Error(t, err)
	require.Contains(t, err.Error(), "redis backend failure")
	require.Empty(t, statuses)
}

func TestSessionLimitCache_GetOldestSessionRetryAfterPassesMaxSessions(t *testing.T) {
	var mu sync.Mutex
	var capturedArgs []string

	addr := startFakeRedisRESPServer(t, func(cmd []string) string {
		if len(cmd) == 0 {
			return "-ERR empty\r\n"
		}
		switch strings.ToUpper(cmd[0]) {
		case "HELLO":
			return "-ERR unknown command HELLO\r\n"
		case "PING":
			return "+PONG\r\n"
		case "EVALSHA":
			mu.Lock()
			capturedArgs = append([]string(nil), cmd...)
			mu.Unlock()
			return ":45\r\n"
		default:
			return "+OK\r\n"
		}
	})

	rdb := redis.NewClient(&redis.Options{Addr: addr, Protocol: 2})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &sessionLimitCache{rdb: rdb, defaultIdleTimeout: 5 * time.Minute}

	retries, err := cache.GetOldestSessionRetryAfterBatch(
		context.Background(),
		[]int64{99},
		map[int64]time.Duration{99: 15 * time.Minute},
		map[int64]int{99: 2},
	)
	require.NoError(t, err)
	require.Equal(t, 45*time.Second, retries[99])
	// EVALSHA sha 1 key idleTimeoutSeconds maxSessions
	require.Len(t, capturedArgs, 6)
	require.Equal(t, "900", capturedArgs[4])
	require.Equal(t, "2", capturedArgs[5])
}
