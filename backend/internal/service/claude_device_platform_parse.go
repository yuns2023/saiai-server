package service

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
)

// Claude device platform observation: normalization of one inbound request
// into (family, arch, major). Everything here is bounded and never fails the
// request; an unrecognized value becomes "unknown" (major: "").

const (
	ClaudeDevicePlatformFamilyWindows = "windows"
	ClaudeDevicePlatformFamilyMacOS   = "macos"
	ClaudeDevicePlatformFamilyLinux   = "linux"
	ClaudeDevicePlatformArchX64       = "x64"
	ClaudeDevicePlatformArchARM64     = "arm64"
	ClaudeDevicePlatformUnknown       = "unknown"

	// claudeDevicePlatformOther marks a value that is present but not one of
	// the known families. It never leaves this file: it only makes a
	// cross-check fail (family unknown).
	claudeDevicePlatformOther = "other"

	// One scan budget per request, shared by messages and system.
	claudeDevicePlatformMaxMessageSlots = 1024
	claudeDevicePlatformMaxTextBlocks   = 64
	claudeDevicePlatformMaxScanBytes    = 512 << 10
	claudeDevicePlatformMaxEnvLines     = 64
	claudeDevicePlatformMaxLineBytes    = 512
	claudeDevicePlatformMaxVersionDigit = 6
	claudeDevicePlatformMaxUserIDBytes  = 4096
	claudeDevicePlatformMaxHeaderBytes  = 32
	claudeDevicePlatformDisplayPrefix   = 8
)

// claudeDevicePlatformDarwinMajors maps the Darwin kernel major to the macOS
// marketing major. Anything not listed is unknown.
var claudeDevicePlatformDarwinMajors = map[int]string{
	19: "10.15",
	20: "11",
	21: "12",
	22: "13",
	23: "14",
	24: "15",
	25: "26",
}

// ClaudeDevicePlatformSample is the normalized platform of one request.
type ClaudeDevicePlatformSample struct {
	Family string // windows / macos / linux / unknown
	Arch   string // x64 / arm64 / unknown
	// Major is "" when unknown. Linux never has one (product decision):
	// Linux is compared by family and arch only, because the kernel version
	// ("Linux 7.0.0-43-generic") is not a distribution major version.
	Major string
}

// claudeDeviceIdentity returns the sha256 digest (hex) of a valid Claude
// Code device id and its first 8 hex digits for display. A device id must
// be exactly 64 ASCII hex characters; anything else is not observed.
func claudeDeviceIdentity(deviceID string) (digest, prefix string, ok bool) {
	if len(deviceID) != 64 {
		return "", "", false
	}
	for i := 0; i < len(deviceID); i++ {
		ch := deviceID[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') && (ch < 'A' || ch > 'F') {
			return "", "", false
		}
	}
	lower := strings.ToLower(deviceID)
	sum := sha256.Sum256([]byte(lower))
	// Clone: the device id may share memory with the whole request body.
	return hex.EncodeToString(sum[:]), strings.Clone(lower[:claudeDevicePlatformDisplayPrefix]), true
}

// claudeDevicePlatformResult is the parse of one inbound request.
type claudeDevicePlatformResult struct {
	Sample ClaudeDevicePlatformSample
	// Overflow reports that a scan cap was hit (the sample is still usable).
	Overflow bool
	// HeaderFamily / HeaderArch are the X-Stainless-Os / X-Stainless-Arch
	// values when present and recognized, "" otherwise.
	HeaderFamily string
	HeaderArch   string
	// BodyFound: a complete "# Environment" section was selected.
	BodyFound bool
	// BodyConflict: the selected section disagrees with itself (Platform:
	// vs OS Version:) or with the X-Stainless-Os header.
	BodyConflict bool
	// BodyVerified: the selected section names one known family in both
	// Platform: and OS Version: (it can be checked against the headers).
	BodyVerified bool
}

// normalizeClaudeDevicePlatform is the top-level-system-only form kept for
// the older request shape; see parseClaudeDevicePlatform.
func normalizeClaudeDevicePlatform(headers http.Header, system any) (ClaudeDevicePlatformSample, bool) {
	result := parseClaudeDevicePlatform(headers, system, nil)
	return result.Sample, result.Overflow
}

// parseClaudeDevicePlatform combines the X-Stainless-* headers (present on
// every Claude Code request) with one complete "# Environment" section
// (main conversation requests only; see
// extractClaudeEnvironmentPlatformFromRequest for where it is looked for).
func parseClaudeDevicePlatform(headers http.Header, system any, messages []any) claudeDevicePlatformResult {
	result := claudeDevicePlatformResult{Sample: ClaudeDevicePlatformSample{Family: ClaudeDevicePlatformUnknown, Arch: ClaudeDevicePlatformUnknown}}
	sample := &result.Sample
	var headerOS, headerArch string
	if headers != nil {
		headerOS = headers.Get("X-Stainless-Os")
		headerArch = headers.Get("X-Stainless-Arch")
	}
	// Real values are a few bytes; longer ones are "present but unknown"
	// and are never trimmed or lower-cased.
	if len(headerOS) > claudeDevicePlatformMaxHeaderBytes {
		headerOS = claudeDevicePlatformOther
	}
	if len(headerArch) > claudeDevicePlatformMaxHeaderBytes {
		headerArch = ""
	}
	switch strings.ToLower(strings.TrimSpace(headerArch)) {
	case "x64":
		sample.Arch = ClaudeDevicePlatformArchX64
	case "arm64":
		sample.Arch = ClaudeDevicePlatformArchARM64
	}
	if sample.Arch != ClaudeDevicePlatformUnknown {
		result.HeaderArch = sample.Arch
	}

	platform, osVersion, overflow := extractClaudeEnvironmentPlatformFromRequest(system, messages)
	result.Overflow = overflow
	result.BodyFound = platform != "" && osVersion != ""
	headerFamily := claudeDeviceFamilyFromHeader(headerOS)
	if isKnownClaudeDeviceFamily(headerFamily) {
		result.HeaderFamily = headerFamily
	}
	platformFamily := claudeDeviceFamilyFromPlatform(platform)
	osFamily := claudeDeviceFamilyFromOSVersion(osVersion)

	// The body family: Platform: and OS Version: must agree with each other.
	bodyFamily := platformFamily
	bodyConsistent := true
	if isKnownClaudeDeviceFamily(platformFamily) && isKnownClaudeDeviceFamily(osFamily) && platformFamily != osFamily {
		bodyConsistent = false
		bodyFamily = claudeDevicePlatformOther
	} else if bodyFamily == "" {
		bodyFamily = osFamily
	}

	switch {
	case isKnownClaudeDeviceFamily(headerFamily):
		// A header/body conflict drops the family for this sample.
		if bodyFamily == "" || bodyFamily == headerFamily {
			sample.Family = headerFamily
		}
	case headerFamily == "":
		if isKnownClaudeDeviceFamily(bodyFamily) {
			sample.Family = bodyFamily
		}
	}
	if result.BodyFound && (!bodyConsistent || (headerFamily != "" && bodyFamily != headerFamily)) {
		result.BodyConflict = true
	}
	result.BodyVerified = result.BodyFound && isKnownClaudeDeviceFamily(platformFamily) && platformFamily == osFamily

	if bodyConsistent && isKnownClaudeDeviceFamily(sample.Family) && osFamily == sample.Family {
		sample.Major = claudeDeviceMajorFromOSVersion(sample.Family, osVersion)
	}
	return result
}

func isKnownClaudeDeviceFamily(family string) bool {
	switch family {
	case ClaudeDevicePlatformFamilyWindows, ClaudeDevicePlatformFamilyMacOS, ClaudeDevicePlatformFamilyLinux:
		return true
	}
	return false
}

// claudeDeviceFamilyFromHeader maps X-Stainless-Os; "" = header missing.
func claudeDeviceFamilyFromHeader(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	switch strings.ToLower(value) {
	case "windows":
		return ClaudeDevicePlatformFamilyWindows
	case "macos":
		return ClaudeDevicePlatformFamilyMacOS
	case "linux":
		return ClaudeDevicePlatformFamilyLinux
	}
	return claudeDevicePlatformOther
}

// claudeDeviceFamilyFromPlatform maps the Node process.platform value.
func claudeDeviceFamilyFromPlatform(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	switch strings.ToLower(value) {
	case "win32":
		return ClaudeDevicePlatformFamilyWindows
	case "darwin":
		return ClaudeDevicePlatformFamilyMacOS
	case "linux":
		return ClaudeDevicePlatformFamilyLinux
	}
	return claudeDevicePlatformOther
}

func claudeDeviceFamilyFromOSVersion(value string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(value), " ")
	switch first {
	case "Darwin":
		return ClaudeDevicePlatformFamilyMacOS
	case "Windows":
		return ClaudeDevicePlatformFamilyWindows
	case "Linux":
		return ClaudeDevicePlatformFamilyLinux
	}
	return ""
}

func claudeDeviceMajorFromOSVersion(family, value string) string {
	fields := strings.Fields(value)
	switch family {
	case ClaudeDevicePlatformFamilyMacOS:
		// "Darwin 24.3.0": the kernel major selects the macOS major.
		if len(fields) < 2 || fields[0] != "Darwin" {
			return ""
		}
		digits, _, _ := strings.Cut(fields[1], ".")
		n, ok := parseClaudeDeviceVersionNumber(digits, 3)
		if !ok {
			return ""
		}
		return claudeDevicePlatformDarwinMajors[n]
	case ClaudeDevicePlatformFamilyWindows:
		// "Windows 11 Pro 10.0.26200": only the NT build counts; the
		// marketing text is not trusted. Server editions are unknown.
		if strings.Contains(strings.ToLower(value), "server") {
			return ""
		}
		for _, field := range fields {
			parts := strings.Split(field, ".")
			if len(parts) != 3 || parts[0] != "10" || parts[1] != "0" {
				continue
			}
			build, ok := parseClaudeDeviceVersionNumber(parts[2], claudeDevicePlatformMaxVersionDigit)
			if !ok {
				return ""
			}
			switch {
			case build >= 22000:
				return "11"
			case build >= 10240:
				return "10"
			}
			return ""
		}
	}
	return ""
}

func parseClaudeDeviceVersionNumber(digits string, maxDigits int) (int, bool) {
	if digits == "" || len(digits) > maxDigits {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

// claudeEnvironmentScanBudget is the one budget shared by every text a
// request scan looks at (messages and top-level system together), so a long
// messages array, many blocks or huge texts all stay bounded.
type claudeEnvironmentScanBudget struct {
	slots    int // message entries looked at (any role)
	blocks   int // text values scanned
	bytes    int // bytes scanned
	overflow bool
}

func newClaudeEnvironmentScanBudget() *claudeEnvironmentScanBudget {
	return &claudeEnvironmentScanBudget{
		slots:  claudeDevicePlatformMaxMessageSlots,
		blocks: claudeDevicePlatformMaxTextBlocks,
		bytes:  claudeDevicePlatformMaxScanBytes,
	}
}

// extractClaudeEnvironmentPlatform is the top-level-system-only scan (the
// shape of older Claude Code releases).
func extractClaudeEnvironmentPlatform(system any) (platform, osVersion string, overflow bool) {
	return extractClaudeEnvironmentPlatformFromRequest(system, nil)
}

// extractClaudeEnvironmentPlatformFromRequest returns the Platform: and OS
// Version: values of one complete "# Environment" section (both values
// present, read from the same text; fields are never combined across texts
// or messages).
//
// Current Claude Code sends the section as a messages entry
// {"role":"system","content": string | [{type:"text",text}]} appended after
// every user turn, so messages are searched first, from the last entry
// backwards (the latest state wins). The top-level system field is searched
// only when messages have no complete section (older releases). overflow
// reports a hit scan cap.
func extractClaudeEnvironmentPlatformFromRequest(system any, messages []any) (platform, osVersion string, overflow bool) {
	budget := newClaudeEnvironmentScanBudget()
	if p, o, ok := scanClaudeEnvironmentMessages(messages, budget); ok {
		return p, o, budget.overflow
	}
	if budget.overflow {
		// The messages were not searched completely: a newer section may
		// exist there, so the lower-priority system field is not used.
		return "", "", true
	}
	if p, o, ok := scanClaudeEnvironmentSystem(system, budget); ok {
		return p, o, budget.overflow
	}
	return "", "", budget.overflow
}

// takeBlock consumes one text-block slot of the budget (every array
// element examined counts, whatever its type).
func (b *claudeEnvironmentScanBudget) takeBlock() bool {
	if b.blocks <= 0 || b.bytes <= 0 {
		b.overflow = true
		return false
	}
	b.blocks--
	return true
}

func scanClaudeEnvironmentMessages(messages []any, budget *claudeEnvironmentScanBudget) (string, string, bool) {
	for i := len(messages) - 1; i >= 0; i-- {
		if budget.slots <= 0 {
			budget.overflow = true
			return "", "", false
		}
		budget.slots--
		m, ok := messages[i].(map[string]any)
		if !ok {
			continue
		}
		if role, _ := m["role"].(string); role != "system" {
			continue
		}
		switch content := m["content"].(type) {
		case string:
			if !budget.takeBlock() {
				return "", "", false
			}
			if p, o, ok := scanClaudeEnvironmentText(content, budget); ok {
				return p, o, true
			}
		case []any:
			// The last text block of the message first, like the messages.
			for j := len(content) - 1; j >= 0; j-- {
				if !budget.takeBlock() {
					return "", "", false
				}
				text, ok := claudeEnvironmentTextBlock(content[j])
				if !ok {
					continue
				}
				if p, o, ok := scanClaudeEnvironmentText(text, budget); ok {
					return p, o, true
				}
			}
		}
	}
	return "", "", false
}

func scanClaudeEnvironmentSystem(system any, budget *claudeEnvironmentScanBudget) (string, string, bool) {
	switch v := system.(type) {
	case string:
		if !budget.takeBlock() {
			return "", "", false
		}
		return scanClaudeEnvironmentText(v, budget)
	case []any:
		for _, block := range v {
			if !budget.takeBlock() {
				return "", "", false
			}
			text, ok := claudeEnvironmentTextBlock(block)
			if !ok {
				continue
			}
			if p, o, ok := scanClaudeEnvironmentText(text, budget); ok {
				return p, o, true
			}
		}
	}
	return "", "", false
}

// claudeEnvironmentTextBlock returns the text of a {"type":"text"} block.
func claudeEnvironmentTextBlock(block any) (string, bool) {
	m, ok := block.(map[string]any)
	if !ok {
		return "", false
	}
	if kind, _ := m["type"].(string); kind != "text" {
		return "", false
	}
	text, ok := m["text"].(string)
	return text, ok && text != ""
}

// scanClaudeEnvironmentText scans one text value (its block slot already
// taken) within the shared byte budget and reports a complete section.
func scanClaudeEnvironmentText(text string, budget *claudeEnvironmentScanBudget) (string, string, bool) {
	if text == "" {
		return "", "", false
	}
	if budget.bytes <= 0 {
		budget.overflow = true
		return "", "", false
	}
	consumed := min(len(text), budget.bytes)
	if len(text) > budget.bytes {
		// Never read a line cut by the budget as if it were complete.
		text = text[:budget.bytes]
		if cut := strings.LastIndexAny(text, "\r\n"); cut >= 0 {
			text = text[:cut]
		} else {
			text = ""
		}
		budget.overflow = true
	}
	budget.bytes -= consumed
	p, o, found, overflow := scanClaudeEnvironmentSection(text)
	budget.overflow = budget.overflow || overflow
	if found && p != "" && o != "" {
		return p, o, true
	}
	return "", "", false
}

// scanClaudeEnvironmentSection walks the lines once (linear in the text)
// and returns the values of the LAST complete "# Environment" section of
// the text. The section boundaries are the ones the environment rewrite
// uses (isClaudeEnvironmentHeadingLine / isClaudeEnvironmentSectionEnd):
// a section opens at an "# Environment" heading line and ends at the next
// Markdown heading line (which may open the next section). A section is
// complete when it has both values; one that repeats a field with another
// value is not a sample. Values are read from at most
// claudeDevicePlatformMaxEnvLines lines per section; over-long lines are
// never parsed as values.
func scanClaudeEnvironmentSection(text string) (platform, osVersion string, found, overflow bool) {
	type section struct {
		platform, osVersion string
		conflict, open      bool
		lines               int
	}
	var current section
	finish := func() {
		if current.open && !current.conflict && current.platform != "" && current.osVersion != "" {
			platform, osVersion = current.platform, current.osVersion
		}
		current = section{}
	}
	for len(text) > 0 {
		var line string
		line, _, text = nextClaudeEnvironmentLine(text)
		if current.open && isClaudeEnvironmentSectionEnd(line) {
			finish()
		}
		if !current.open {
			if isClaudeEnvironmentHeadingLine(line) {
				current.open, found = true, true
			}
			continue
		}
		current.lines++
		if current.lines > claudeDevicePlatformMaxEnvLines {
			if current.lines == claudeDevicePlatformMaxEnvLines+1 {
				overflow = true
			}
			continue
		}
		if len(line) > claudeDevicePlatformMaxLineBytes {
			overflow = true
			continue
		}
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
		if value, ok := strings.CutPrefix(trimmed, "Platform:"); ok {
			value = strings.TrimSpace(value)
			if current.platform == "" {
				current.platform = value
			} else if value != current.platform {
				current.conflict = true
			}
		} else if value, ok := strings.CutPrefix(trimmed, "OS Version:"); ok {
			value = strings.TrimSpace(value)
			if current.osVersion == "" {
				current.osVersion = value
			} else if value != current.osVersion {
				current.conflict = true
			}
		}
	}
	finish()
	return platform, osVersion, found, overflow
}
