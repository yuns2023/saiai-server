package httputil

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	kgzip "github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// Request body content codings accepted by DecodeRequestBody.
const (
	ContentEncodingIdentity = "identity"
	ContentEncodingGzip     = "gzip"
	ContentEncodingZstd     = "zstd"
)

// Typed request-body decoding failures. Callers map them to their protocol's
// error contract (for Anthropic: 415 / 400 / 413 request_too_large).
var (
	// ErrUnsupportedContentEncoding: a coding other than identity/gzip/zstd,
	// or more than one coding (stacked "gzip, gzip" or repeated headers).
	ErrUnsupportedContentEncoding = errors.New("unsupported request content encoding")
	// ErrCorruptRequestBody: the compressed stream is invalid (bad header,
	// truncated, checksum mismatch, trailing garbage).
	ErrCorruptRequestBody = errors.New("corrupt compressed request body")
	// ErrDecodedRequestBodyTooLarge: the decoded output exceeds the limit.
	ErrDecodedRequestBodyTooLarge = errors.New("decoded request body too large")
)

// requestCodecConcurrency bounds how many request bodies are decoded (and,
// separately, encoded) at the same time in this process. Each slot is held
// only for one decode/encode call, never for a handler's lifetime.
const requestCodecConcurrency = 4

var (
	requestDecodeSlots = make(chan struct{}, requestCodecConcurrency)
	requestEncodeSlots = make(chan struct{}, requestCodecConcurrency)
)

func acquireCodecSlot(ctx context.Context, slots chan struct{}) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// A request canceled before or while waiting never takes a slot (select
	// may pick a free slot even when ctx is already done).
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-slots
			return nil, err
		}
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ParseRequestContentEncoding returns the single request content coding named
// by the Content-Encoding header values (case-insensitive, trimmed). No
// header, or an empty value, means identity. More than one header line, a
// list of codings, or any coding other than identity/gzip/zstd is
// ErrUnsupportedContentEncoding.
func ParseRequestContentEncoding(values []string) (string, error) {
	switch len(values) {
	case 0:
		return ContentEncodingIdentity, nil
	case 1:
	default:
		return "", fmt.Errorf("%w: %d Content-Encoding headers", ErrUnsupportedContentEncoding, len(values))
	}
	encoding := strings.ToLower(strings.TrimSpace(values[0]))
	if strings.Contains(encoding, ",") {
		return "", fmt.Errorf("%w: multiple codings %q", ErrUnsupportedContentEncoding, encoding)
	}
	switch encoding {
	case "", ContentEncodingIdentity:
		return ContentEncodingIdentity, nil
	case ContentEncodingGzip, ContentEncodingZstd:
		return encoding, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedContentEncoding, encoding)
	}
}

// DecodeRequestBody decodes a request body sent with the given coding (as
// returned by ParseRequestContentEncoding). The decoded output is capped at
// maxDecodedBytes. identity returns body unchanged. Compressed bodies are
// decoded under a process-wide concurrency slot acquired with ctx; the slot
// is released before this function returns.
func DecodeRequestBody(ctx context.Context, body []byte, encoding string, maxDecodedBytes int64) ([]byte, error) {
	switch encoding {
	case "", ContentEncodingIdentity:
		return body, nil
	case ContentEncodingGzip, ContentEncodingZstd:
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedContentEncoding, encoding)
	}
	if maxDecodedBytes <= 0 {
		return nil, fmt.Errorf("invalid decoded request body limit %d", maxDecodedBytes)
	}
	release, err := acquireCodecSlot(ctx, requestDecodeSlots)
	if err != nil {
		return nil, err
	}
	defer release()
	if encoding == ContentEncodingGzip {
		return decodeGzipRequestBody(body, maxDecodedBytes)
	}
	return decodeZstdRequestBody(body, maxDecodedBytes)
}

// decodeGzipRequestBody reads every gzip member (multistream) up to the limit.
// Anything after the last member that is not another valid member fails with
// a header error, so trailing garbage is rejected as corrupt.
func decodeGzipRequestBody(body []byte, limit int64) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: gzip header: %v", ErrCorruptRequestBody, err)
	}
	defer func() { _ = reader.Close() }()
	return readDecodedLimited(reader, limit, ContentEncodingGzip)
}

func decodeZstdRequestBody(body []byte, limit int64) ([]byte, error) {
	reader, err := zstd.NewReader(bytes.NewReader(body),
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(uint64(limit)),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: zstd init: %v", ErrCorruptRequestBody, err)
	}
	defer reader.Close()
	return readDecodedLimited(reader, limit, ContentEncodingZstd)
}

// isZstdOverLimit: the frame declares a content size (ErrDecoderSizeExceeded)
// or a window (ErrWindowSizeExceeded; the decoder caps the window at its max
// memory, i.e. the body limit) above the limit. Both are answered 413 even if
// the real output would have been small: the gateway refuses to allocate a
// window larger than the largest body it accepts. Note that the decoder also
// reports a block larger than the declared window with
// ErrWindowSizeExceeded, so such a malformed frame is 413 rather than 400.
func isZstdOverLimit(err error) bool {
	return errors.Is(err, zstd.ErrDecoderSizeExceeded) || errors.Is(err, zstd.ErrWindowSizeExceeded)
}

func readDecodedLimited(reader io.Reader, limit int64, encoding string) ([]byte, error) {
	decoded, err := io.ReadAll(io.LimitReader(reader, limit+1))
	// Output above the limit is reported as too large even if the decoder
	// also failed in the same read: the client did send more than allowed.
	if int64(len(decoded)) > limit {
		return nil, fmt.Errorf("%w: exceeds %d bytes", ErrDecodedRequestBodyTooLarge, limit)
	}
	if err != nil {
		if encoding == ContentEncodingZstd && isZstdOverLimit(err) {
			return nil, fmt.Errorf("%w: zstd frame needs more than %d bytes: %v", ErrDecodedRequestBodyTooLarge, limit, err)
		}
		return nil, fmt.Errorf("%w: %s: %v", ErrCorruptRequestBody, encoding, err)
	}
	return decoded, nil
}

// RequestGzipLevel is the level used when the gateway gzips a request body for
// an upstream. Measured with klauspost/compress on 1.1 MB of conversation-like
// JSON (4 threads): level 1 → 23.6% of the input at ~320 MB/s, level 4 →
// 20.7% at ~220 MB/s, level 6 → 19.0% at ~180 MB/s, level 9 → 18.0% at
// ~26 MB/s. Level 4 keeps almost all of the size win at moderate CPU (a 25 MB
// body encodes in ~0.1 s on one core).
const RequestGzipLevel = 4

var requestGzipWriters = sync.Pool{
	New: func() any {
		w, _ := kgzip.NewWriterLevel(io.Discard, RequestGzipLevel)
		return w
	},
}

// GzipEncodeRequestBody gzips body as a single member under a process-wide
// encode slot acquired with ctx (released before returning).
func GzipEncodeRequestBody(ctx context.Context, body []byte) ([]byte, error) {
	release, err := acquireCodecSlot(ctx, requestEncodeSlots)
	if err != nil {
		return nil, err
	}
	defer release()
	writer, ok := requestGzipWriters.Get().(*kgzip.Writer)
	if !ok || writer == nil {
		writer, err = kgzip.NewWriterLevel(io.Discard, RequestGzipLevel)
		if err != nil {
			return nil, err
		}
	}
	var buf bytes.Buffer
	buf.Grow(len(body)/3 + 64)
	writer.Reset(&buf)
	if _, err := writer.Write(body); err != nil {
		return nil, fmt.Errorf("gzip encode request body: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("gzip close request body: %w", err)
	}
	writer.Reset(io.Discard)
	requestGzipWriters.Put(writer)
	return buf.Bytes(), nil
}

// BodyTooLargeMessage is the client message for a request body over limit.
func BodyTooLargeMessage(limit int64) string {
	return fmt.Sprintf("Request body too large, limit is %s", formatBodyLimit(limit))
}

func formatBodyLimit(limit int64) string {
	const mb = 1024 * 1024
	if limit >= mb {
		return fmt.Sprintf("%dMB", limit/mb)
	}
	return fmt.Sprintf("%dB", limit)
}

// AnthropicRequestDecodeError maps a DecodeRequestBody / ParseRequestContentEncoding
// error to the Anthropic error contract: unsupported coding → 415
// invalid_request_error, decoded output over limit → 413 request_too_large,
// anything else (corrupt stream, canceled wait) → 400 invalid_request_error.
func AnthropicRequestDecodeError(err error, limit int64) (status int, errType, message string) {
	switch {
	case errors.Is(err, ErrUnsupportedContentEncoding):
		return 415, "invalid_request_error", "Unsupported Content-Encoding; supported request codings are gzip and zstd"
	case errors.Is(err, ErrDecodedRequestBodyTooLarge):
		return 413, "request_too_large", BodyTooLargeMessage(limit)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return 400, "invalid_request_error", "Request canceled while decoding the request body"
	default:
		return 400, "invalid_request_error", "Failed to decode request body"
	}
}
