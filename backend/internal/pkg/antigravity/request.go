package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
)

// Request/response size and metadata limits for the Antigravity gateway.
const (
	MaxGenerateRawBodyBytes     int64 = 64 << 20 // 64 MiB
	MaxGenerateDecodedBodyBytes int64 = 64 << 20 // 64 MiB
	MaxControlRawBodyBytes      int64 = 4 << 20  // 4 MiB
	MaxControlDecodedBodyBytes  int64 = 4 << 20  // 4 MiB
	MaxErrorBodyBytes           int64 = 64 << 10 // 64 KiB
	MaxModelNameBytes                 = 128
	MaxSessionKeyBytes                = 256
	MaxThinkingLevelBytes             = 32
	MaxClientUserAgentBytes           = 512
	MaxAccountTrackBytes              = 64
	maxJSONSkipDepth                  = 128
)

var (
	// ErrConnectionContentEncoding is returned when Connection names content-encoding
	// alongside a Content-Encoding header (HTTP hop-by-hop smuggling guard).
	ErrConnectionContentEncoding = errors.New("connection header must not list content-encoding when content-encoding is present")
	// ErrUnsupportedEncoding is returned for any coding other than identity or gzip.
	ErrUnsupportedEncoding = errors.New("unsupported content-encoding; only identity and gzip are allowed")
	// ErrInvalidRequestJSON is returned when the request body is not a single valid UTF-8 JSON object.
	ErrInvalidRequestJSON = errors.New("invalid request json")
	// ErrDuplicateModelKey is returned when top-level JSON contains duplicate model keys (including case variants).
	ErrDuplicateModelKey = errors.New("duplicate top-level model field")
	// ErrInvalidModel is returned when model is missing, non-string, empty, or exceeds 128 bytes.
	ErrInvalidModel = errors.New("invalid or missing model field")
)

// GenerateRequestMeta holds metadata extracted by streaming over the decoded
// streamGenerateContent JSON object without constructing a full AST.
type GenerateRequestMeta struct {
	Model         string
	SessionKey    string
	ThinkingLevel string
}

// HasConnectionContentEncoding reports whether any Connection header token
// (comma-separated, case-insensitive) equals "content-encoding".
func HasConnectionContentEncoding(headers http.Header) bool {
	for _, val := range headers.Values("Connection") {
		for _, tok := range strings.Split(val, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "content-encoding") {
				return true
			}
		}
	}
	return false
}

// ValidateAndParseRequestEncoding enforces the Antigravity encoding allowlist:
// only identity (or absent/empty) and gzip are permitted; zstd and all other
// encodings are rejected with ErrUnsupportedEncoding.
func ValidateAndParseRequestEncoding(headers http.Header) (string, error) {
	ceValues := headers.Values("Content-Encoding")
	if len(ceValues) > 0 && HasConnectionContentEncoding(headers) {
		return "", ErrConnectionContentEncoding
	}
	encoding, err := pkghttputil.ParseRequestContentEncoding(ceValues)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUnsupportedEncoding, err)
	}
	switch encoding {
	case "", pkghttputil.ContentEncodingIdentity:
		return pkghttputil.ContentEncodingIdentity, nil
	case pkghttputil.ContentEncodingGzip:
		return pkghttputil.ContentEncodingGzip, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrUnsupportedEncoding, encoding)
	}
}

// DecodeBodyBounded validates the decoded body size for BOTH identity and gzip
// encodings against maxDecoded.
func DecodeBodyBounded(ctx context.Context, raw []byte, encoding string, maxDecoded int64) ([]byte, error) {
	switch encoding {
	case "", pkghttputil.ContentEncodingIdentity:
		if int64(len(raw)) > maxDecoded {
			return nil, fmt.Errorf("%w: exceeds %d bytes", pkghttputil.ErrDecodedRequestBodyTooLarge, maxDecoded)
		}
		return raw, nil
	case pkghttputil.ContentEncodingGzip:
		return pkghttputil.DecodeRequestBody(ctx, raw, pkghttputil.ContentEncodingGzip, maxDecoded)
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedEncoding, encoding)
	}
}

// ExtractGenerateRequestMeta streams through decoded JSON using
// json.Decoder.Token() to validate a single UTF-8 JSON object, reject any
// duplicate top-level model keys (including case variants like model + Model),
// extract model (required, <=128B), extract session affinity key with priority
// request.labels.root_cascade_id -> request.labels.cascade_id ->
// request.sessionId (<=256B, overlong ignored), and extract optional
// request.generationConfig.thinkingConfig.thinkingLevel (<=32B, invalid ignored).
func ExtractGenerateRequestMeta(decoded []byte) (GenerateRequestMeta, error) {
	if !utf8.Valid(decoded) {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}
	dec := json.NewDecoder(bytes.NewReader(decoded))

	tok, err := dec.Token()
	if err != nil {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}

	var meta GenerateRequestMeta
	var modelKeySeen bool
	var rootCascadeID, cascadeID, sessionID string

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return GenerateRequestMeta{}, ErrInvalidRequestJSON
		}
		key, ok := keyTok.(string)
		if !ok {
			return GenerateRequestMeta{}, ErrInvalidRequestJSON
		}

		if strings.EqualFold(key, "model") {
			if modelKeySeen {
				return GenerateRequestMeta{}, ErrDuplicateModelKey
			}
			modelKeySeen = true
			valTok, err := dec.Token()
			if err != nil {
				return GenerateRequestMeta{}, ErrInvalidRequestJSON
			}
			if key != "model" {
				// Case-variant top-level key without exact "model" is rejected.
				if d, isDelim := valTok.(json.Delim); isDelim && (d == '{' || d == '[') {
					if err := skipJSONContainer(dec, d, 1); err != nil {
						return GenerateRequestMeta{}, ErrInvalidRequestJSON
					}
				}
				return GenerateRequestMeta{}, ErrInvalidModel
			}
			modelStr, ok := valTok.(string)
			if !ok {
				if d, isDelim := valTok.(json.Delim); isDelim && (d == '{' || d == '[') {
					if err := skipJSONContainer(dec, d, 1); err != nil {
						return GenerateRequestMeta{}, ErrInvalidRequestJSON
					}
				}
				return GenerateRequestMeta{}, ErrInvalidModel
			}
			modelStr = strings.TrimSpace(modelStr)
			if modelStr == "" || len(modelStr) > MaxModelNameBytes || HasControlChar(modelStr) {
				return GenerateRequestMeta{}, ErrInvalidModel
			}
			meta.Model = modelStr
			continue
		}

		if key == "request" {
			rc, ci, si, tl, err := scanRequestFields(dec)
			if err != nil {
				return GenerateRequestMeta{}, ErrInvalidRequestJSON
			}
			if rc != "" {
				rootCascadeID = rc
			}
			if ci != "" {
				cascadeID = ci
			}
			if si != "" {
				sessionID = si
			}
			if tl != "" {
				meta.ThinkingLevel = tl
			}
			continue
		}

		if err := skipJSONValue(dec, 1); err != nil {
			return GenerateRequestMeta{}, ErrInvalidRequestJSON
		}
	}

	// Consume closing '}' of root object.
	endTok, err := dec.Token()
	if err != nil {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}

	// Reject trailing tokens / second JSON object.
	if _, err := dec.Token(); err != io.EOF {
		return GenerateRequestMeta{}, ErrInvalidRequestJSON
	}

	if meta.Model == "" {
		return GenerateRequestMeta{}, ErrInvalidModel
	}

	switch {
	case isValidSessionKey(rootCascadeID):
		meta.SessionKey = rootCascadeID
	case isValidSessionKey(cascadeID):
		meta.SessionKey = cascadeID
	case isValidSessionKey(sessionID):
		meta.SessionKey = sessionID
	}
	return meta, nil
}

func scanRequestFields(dec *json.Decoder) (rootCascadeID, cascadeID, sessionID, thinkingLevel string, err error) {
	tok, err := dec.Token()
	if err != nil {
		return "", "", "", "", err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return "", "", "", "", nil
	}
	if d != '{' {
		return "", "", "", "", skipJSONContainer(dec, d, 2)
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return "", "", "", "", err
		}
		k, ok := kTok.(string)
		if !ok {
			return "", "", "", "", ErrInvalidRequestJSON
		}
		switch k {
		case "sessionId":
			vTok, err := dec.Token()
			if err != nil {
				return "", "", "", "", err
			}
			if s, ok := vTok.(string); ok {
				if trimmed := strings.TrimSpace(s); isValidSessionKey(trimmed) {
					sessionID = trimmed
				}
			} else if vd, ok := vTok.(json.Delim); ok && (vd == '{' || vd == '[') {
				if err := skipJSONContainer(dec, vd, 2); err != nil {
					return "", "", "", "", err
				}
			}
		case "labels":
			rc, ci, err := scanLabelsFields(dec)
			if err != nil {
				return "", "", "", "", err
			}
			if rc != "" {
				rootCascadeID = rc
			}
			if ci != "" {
				cascadeID = ci
			}
		case "generationConfig":
			tl, err := scanGenerationConfigFields(dec)
			if err != nil {
				return "", "", "", "", err
			}
			if tl != "" {
				thinkingLevel = tl
			}
		default:
			if err := skipJSONValue(dec, 2); err != nil {
				return "", "", "", "", err
			}
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return "", "", "", "", err
	}
	if ed, ok := endTok.(json.Delim); !ok || ed != '}' {
		return "", "", "", "", ErrInvalidRequestJSON
	}
	return rootCascadeID, cascadeID, sessionID, thinkingLevel, nil
}

func scanGenerationConfigFields(dec *json.Decoder) (thinkingLevel string, err error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return "", nil
	}
	if d != '{' {
		return "", skipJSONContainer(dec, d, 3)
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return "", err
		}
		k, ok := kTok.(string)
		if !ok {
			return "", ErrInvalidRequestJSON
		}
		if k == "thinkingConfig" {
			tl, err := scanThinkingConfigFields(dec)
			if err != nil {
				return "", err
			}
			if tl != "" {
				thinkingLevel = tl
			}
			continue
		}
		if err := skipJSONValue(dec, 3); err != nil {
			return "", err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return "", err
	}
	if ed, ok := endTok.(json.Delim); !ok || ed != '}' {
		return "", ErrInvalidRequestJSON
	}
	return thinkingLevel, nil
}

func scanThinkingConfigFields(dec *json.Decoder) (thinkingLevel string, err error) {
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return "", nil
	}
	if d != '{' {
		return "", skipJSONContainer(dec, d, 4)
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return "", err
		}
		k, ok := kTok.(string)
		if !ok {
			return "", ErrInvalidRequestJSON
		}
		if k == "thinkingLevel" {
			vTok, err := dec.Token()
			if err != nil {
				return "", err
			}
			if s, ok := vTok.(string); ok {
				if trimmed := strings.TrimSpace(s); isValidThinkingLevel(trimmed) {
					thinkingLevel = trimmed
				}
			} else if vd, ok := vTok.(json.Delim); ok && (vd == '{' || vd == '[') {
				if err := skipJSONContainer(dec, vd, 4); err != nil {
					return "", err
				}
			}
			continue
		}
		if err := skipJSONValue(dec, 4); err != nil {
			return "", err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return "", err
	}
	if ed, ok := endTok.(json.Delim); !ok || ed != '}' {
		return "", ErrInvalidRequestJSON
	}
	return thinkingLevel, nil
}

func scanLabelsFields(dec *json.Decoder) (rootCascadeID, cascadeID string, err error) {
	tok, err := dec.Token()
	if err != nil {
		return "", "", err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return "", "", nil
	}
	if d != '{' {
		return "", "", skipJSONContainer(dec, d, 3)
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return "", "", err
		}
		k, ok := kTok.(string)
		if !ok {
			return "", "", ErrInvalidRequestJSON
		}
		switch k {
		case "root_cascade_id":
			vTok, err := dec.Token()
			if err != nil {
				return "", "", err
			}
			if s, ok := vTok.(string); ok {
				if trimmed := strings.TrimSpace(s); isValidSessionKey(trimmed) {
					rootCascadeID = trimmed
				}
			} else if vd, ok := vTok.(json.Delim); ok && (vd == '{' || vd == '[') {
				if err := skipJSONContainer(dec, vd, 3); err != nil {
					return "", "", err
				}
			}
		case "cascade_id":
			vTok, err := dec.Token()
			if err != nil {
				return "", "", err
			}
			if s, ok := vTok.(string); ok {
				if trimmed := strings.TrimSpace(s); isValidSessionKey(trimmed) {
					cascadeID = trimmed
				}
			} else if vd, ok := vTok.(json.Delim); ok && (vd == '{' || vd == '[') {
				if err := skipJSONContainer(dec, vd, 3); err != nil {
					return "", "", err
				}
			}
		default:
			if err := skipJSONValue(dec, 3); err != nil {
				return "", "", err
			}
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return "", "", err
	}
	if ed, ok := endTok.(json.Delim); !ok || ed != '}' {
		return "", "", ErrInvalidRequestJSON
	}
	return rootCascadeID, cascadeID, nil
}

func skipJSONValue(dec *json.Decoder, depth int) error {
	if depth > maxJSONSkipDepth {
		return ErrInvalidRequestJSON
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); ok && (d == '{' || d == '[') {
		return skipJSONContainer(dec, d, depth)
	}
	return nil
}

func skipJSONContainer(dec *json.Decoder, open json.Delim, depth int) error {
	if depth > maxJSONSkipDepth {
		return ErrInvalidRequestJSON
	}
	expectedClose := json.Delim('}')
	if open == '[' {
		expectedClose = ']'
	}
	for dec.More() {
		if open == '{' {
			if _, err := dec.Token(); err != nil {
				return err
			}
		}
		if err := skipJSONValue(dec, depth+1); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return err
	}
	if ed, ok := endTok.(json.Delim); !ok || ed != expectedClose {
		return ErrInvalidRequestJSON
	}
	return nil
}

func isValidSessionKey(s string) bool {
	return s != "" && len(s) <= MaxSessionKeyBytes && !HasControlChar(s)
}

func isValidThinkingLevel(s string) bool {
	return s != "" && len(s) <= MaxThinkingLevelBytes && !HasControlChar(s)
}

// HasControlChar reports whether s contains any ASCII control byte (<0x20 or 0x7f).
func HasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
