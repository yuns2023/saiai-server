//go:build unit

package httputil

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, err := w.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func gunzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return out
}

func TestParseRequestContentEncoding(t *testing.T) {
	for _, tc := range []struct {
		values []string
		want   string
	}{
		{nil, ContentEncodingIdentity},
		{[]string{""}, ContentEncodingIdentity},
		{[]string{" identity "}, ContentEncodingIdentity},
		{[]string{"GZIP "}, ContentEncodingGzip},
		{[]string{"Zstd"}, ContentEncodingZstd},
	} {
		got, err := ParseRequestContentEncoding(tc.values)
		require.NoError(t, err, tc.values)
		require.Equal(t, tc.want, got, tc.values)
	}
	for _, values := range [][]string{
		{"gzip, gzip"},
		{"gzip,identity"},
		{"gzip", "gzip"},
		{"identity", "identity"},
		{"br"},
		{"x-gzip"},
		{"deflate"},
	} {
		_, err := ParseRequestContentEncoding(values)
		require.ErrorIs(t, err, ErrUnsupportedContentEncoding, values)
	}
}

func TestDecodeRequestBodyGzip(t *testing.T) {
	ctx := context.Background()
	plain := []byte(`{"model":"m","messages":[{"role":"user","content":"` + strings.Repeat("hello ", 200) + `"}]}`)

	got, err := DecodeRequestBody(ctx, gzipBytes(t, plain), ContentEncodingGzip, 1<<20)
	require.NoError(t, err)
	require.Equal(t, plain, got)

	// Multi-member gzip decodes to the concatenation of all members.
	multi := append(gzipBytes(t, plain[:100]), gzipBytes(t, plain[100:])...)
	got, err = DecodeRequestBody(ctx, multi, ContentEncodingGzip, 1<<20)
	require.NoError(t, err)
	require.Equal(t, plain, got)

	// Exactly at the limit is accepted; one byte over is too large.
	got, err = DecodeRequestBody(ctx, gzipBytes(t, plain), ContentEncodingGzip, int64(len(plain)))
	require.NoError(t, err)
	require.Equal(t, plain, got)
	_, err = DecodeRequestBody(ctx, gzipBytes(t, plain), ContentEncodingGzip, int64(len(plain)-1))
	require.ErrorIs(t, err, ErrDecodedRequestBodyTooLarge)
	require.NotErrorIs(t, err, ErrCorruptRequestBody)

	valid := gzipBytes(t, plain)
	truncated := valid[:len(valid)-5]
	badCRC := append([]byte(nil), valid...)
	badCRC[len(badCRC)-8] ^= 0xff // CRC32 trailer
	trailing := append(append([]byte(nil), valid...), []byte("garbage-after-member")...)
	for name, body := range map[string][]byte{
		"truncated":        truncated,
		"crc":              badCRC,
		"trailing garbage": trailing,
		"not gzip":         []byte(`{"model":"m"}`),
		"empty":            {},
		// Some encoders pad with zero bytes after the last member; Go's
		// reader treats them as a broken next member. Pinned as strict 400.
		"trailing zero bytes": append(append([]byte(nil), valid...), 0, 0, 0, 0),
	} {
		_, err := DecodeRequestBody(ctx, body, ContentEncodingGzip, 1<<20)
		require.ErrorIs(t, err, ErrCorruptRequestBody, name)
		require.NotErrorIs(t, err, ErrDecodedRequestBodyTooLarge, name)
	}
}

func TestDecodeRequestBodyZstd(t *testing.T) {
	ctx := context.Background()
	plain := []byte(`{"model":"m","pad":"` + strings.Repeat("z", 4096) + `"}`)
	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	frame := encoder.EncodeAll(plain, nil)
	require.NoError(t, encoder.Close())

	got, err := DecodeRequestBody(ctx, frame, ContentEncodingZstd, 1<<20)
	require.NoError(t, err)
	require.Equal(t, plain, got)

	// The frame declares its content size: over the limit is too large.
	_, err = DecodeRequestBody(ctx, frame, ContentEncodingZstd, 2048)
	require.ErrorIs(t, err, ErrDecodedRequestBodyTooLarge)

	// A streaming frame without a content size hits the output cap instead.
	var stream bytes.Buffer
	streamEncoder, err := zstd.NewWriter(&stream, zstd.WithWindowSize(1<<10), zstd.WithSingleSegment(false))
	require.NoError(t, err)
	_, err = streamEncoder.Write(plain)
	require.NoError(t, err)
	require.NoError(t, streamEncoder.Flush())
	require.NoError(t, streamEncoder.Close())
	got, err = DecodeRequestBody(ctx, stream.Bytes(), ContentEncodingZstd, 1<<20)
	require.NoError(t, err)
	require.Equal(t, plain, got)
	_, err = DecodeRequestBody(ctx, stream.Bytes(), ContentEncodingZstd, 2048)
	require.ErrorIs(t, err, ErrDecodedRequestBodyTooLarge)

	// A frame whose window is larger than the limit is too large even when
	// its real output is tiny: the decoder refuses to allocate a window
	// above the body limit (see isZstdOverLimit).
	const windowLimit = 64 << 10
	bigWindow := func(payload []byte) []byte {
		var out bytes.Buffer
		w, err := zstd.NewWriter(&out, zstd.WithWindowSize(1<<20), zstd.WithSingleSegment(false))
		require.NoError(t, err)
		_, err = w.Write(payload)
		require.NoError(t, err)
		require.NoError(t, w.Flush()) // without a flush a small stream gets a shrunk window
		require.NoError(t, w.Close())
		var header zstd.Header
		require.NoError(t, header.Decode(out.Bytes()))
		require.Equal(t, uint64(1<<20), header.WindowSize)
		require.False(t, header.HasFCS)
		return out.Bytes()
	}
	large := []byte(strings.Repeat(`{"k":"`+strings.Repeat("v", 100)+`"},`, 2000)) // ~210 KB
	require.Greater(t, len(large), windowLimit)
	for name, payload := range map[string][]byte{"large output": large, "tiny output": []byte(`{"model":"m"}`)} {
		wire := bigWindow(payload)
		got, err := DecodeRequestBody(ctx, wire, ContentEncodingZstd, 1<<20)
		require.NoError(t, err, name)
		require.Equal(t, payload, got, name)
		_, err = DecodeRequestBody(ctx, wire, ContentEncodingZstd, windowLimit)
		require.ErrorIs(t, err, ErrDecodedRequestBodyTooLarge, name)
		require.NotErrorIs(t, err, ErrCorruptRequestBody, name)
		status, errType, _ := AnthropicRequestDecodeError(err, windowLimit)
		require.Equal(t, 413, status, name)
		require.Equal(t, "request_too_large", errType, name)
	}

	for name, body := range map[string][]byte{
		"garbage":          []byte("not zstd at all"),
		"truncated":        frame[:len(frame)/2],
		"trailing garbage": append(append([]byte(nil), frame...), []byte("garbage")...),
	} {
		_, err := DecodeRequestBody(ctx, body, ContentEncodingZstd, 1<<20)
		require.ErrorIs(t, err, ErrCorruptRequestBody, name)
	}
}

func TestDecodeRequestBodyIdentityAndUnsupported(t *testing.T) {
	plain := []byte(`{"model":"m"}`)
	got, err := DecodeRequestBody(context.Background(), plain, ContentEncodingIdentity, 1)
	require.NoError(t, err)
	require.Equal(t, plain, got)
	_, err = DecodeRequestBody(context.Background(), plain, "br", 1<<20)
	require.ErrorIs(t, err, ErrUnsupportedContentEncoding)
}

func TestDecodeRequestBodySlotsRespectCancellationAndRelease(t *testing.T) {
	plain := []byte(`{"model":"m"}`)
	wire := gzipBytes(t, plain)
	// Many sequential decodes: every slot is released when the call returns.
	for i := 0; i < 3*requestCodecConcurrency; i++ {
		_, err := DecodeRequestBody(context.Background(), wire, ContentEncodingGzip, 1<<20)
		require.NoError(t, err)
		_, err = DecodeRequestBody(context.Background(), []byte("bad"), ContentEncodingGzip, 1<<20)
		require.Error(t, err)
	}
	require.Equal(t, 0, len(requestDecodeSlots))

	// Free slots, already-canceled request: no decode, no slot taken.
	canceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, err := DecodeRequestBody(canceled, wire, ContentEncodingGzip, 1<<20)
	require.ErrorIs(t, err, context.Canceled)
	_, err = GzipEncodeRequestBody(canceled, plain)
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 0, len(requestDecodeSlots))
	require.Equal(t, 0, len(requestEncodeSlots))

	// All slots taken: a canceled request stops waiting.
	for i := 0; i < requestCodecConcurrency; i++ {
		requestDecodeSlots <- struct{}{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = DecodeRequestBody(ctx, wire, ContentEncodingGzip, 1<<20)
	require.True(t, errors.Is(err, context.Canceled))
	for i := 0; i < requestCodecConcurrency; i++ {
		<-requestDecodeSlots
	}
	status, errType, _ := AnthropicRequestDecodeError(err, 1<<20)
	require.Equal(t, 400, status)
	require.Equal(t, "invalid_request_error", errType)
}

func TestGzipEncodeRequestBodyRoundTripWithPooledWriters(t *testing.T) {
	a := []byte(`{"model":"a","messages":[]}`)
	b := []byte(`{"model":"b","pad":"` + strings.Repeat("b", 10000) + `"}`)
	for i := 0; i < 3; i++ {
		encodedA, err := GzipEncodeRequestBody(context.Background(), a)
		require.NoError(t, err)
		encodedB, err := GzipEncodeRequestBody(context.Background(), b)
		require.NoError(t, err)
		require.Equal(t, a, gunzipBytes(t, encodedA))
		require.Equal(t, b, gunzipBytes(t, encodedB))
		require.Less(t, len(encodedB), len(b))
	}
	require.Equal(t, 0, len(requestEncodeSlots))
}

func TestAnthropicRequestDecodeError(t *testing.T) {
	_, err := ParseRequestContentEncoding([]string{"br"})
	status, errType, msg := AnthropicRequestDecodeError(err, 1<<20)
	require.Equal(t, 415, status)
	require.Equal(t, "invalid_request_error", errType)
	require.Contains(t, msg, "Content-Encoding")

	_, err = DecodeRequestBody(context.Background(), []byte("bad"), ContentEncodingGzip, 1<<20)
	status, errType, msg = AnthropicRequestDecodeError(err, 1<<20)
	require.Equal(t, 400, status)
	require.Equal(t, "invalid_request_error", errType)
	require.Equal(t, "Failed to decode request body", msg)

	_, err = DecodeRequestBody(context.Background(), gzipBytes(t, []byte(strings.Repeat("x", 4096))), ContentEncodingGzip, 1024)
	status, errType, msg = AnthropicRequestDecodeError(err, 2<<20)
	require.Equal(t, 413, status)
	require.Equal(t, "request_too_large", errType)
	require.Equal(t, "Request body too large, limit is 2MB", msg)
	require.Equal(t, "Request body too large, limit is 512B", BodyTooLargeMessage(512))
}
