package openai

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

// cnZone is built at run time so this file never holds a literal CN zone.
var cnZone = "Asia/" + "Shang" + "hai"

var clientTimeNow = time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC) // LA: 2026-12-14

// clientTimeOutput renders what Codex Desktop's tool returns (JSON.stringify).
func clientTimeOutput(date, zone string) string {
	b, _ := json.Marshal(map[string]string{"currentDate": date, "timeZone": zone})
	// JSON.stringify keeps insertion order: currentDate first.
	if bytes.Index(b, []byte("currentDate")) > bytes.Index(b, []byte("timeZone")) {
		panic("unexpected key order")
	}
	return string(b)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// toolOutputBody is the request shape app-server 0.178 sends after the model
// called the Desktop dynamic tool (measured with a mock Responses provider).
func toolOutputBody(output string) string {
	return `{"model":"gpt-5.5","input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"what is my local date?"}]},` +
		`{"type":"function_call","name":"codex_apps_client_time_context","arguments":"{}","call_id":"call_tz1"},` +
		`{"type":"function_call_output","call_id":"call_tz1","output":` + jsonString(output) + `}]}`
}

func laDate(t *testing.T, now time.Time) string {
	t.Helper()
	d, err := CodexRewriteDate(now)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func outputOf(t *testing.T, body []byte, path string) map[string]string {
	t.Helper()
	if !gjson.ValidBytes(body) {
		t.Fatalf("invalid JSON after rewrite: %s", body)
	}
	var inner map[string]string
	if err := json.Unmarshal([]byte(gjson.GetBytes(body, path).String()), &inner); err != nil {
		t.Fatalf("inner output is not JSON: %v", err)
	}
	return inner
}

func TestClientTimeToolOutputDetectedAndLocated(t *testing.T) {
	body := []byte(toolOutputBody(clientTimeOutput("2026-12-15", cnZone)))
	zone, found := FindChinaTimezone(body)
	if !found || zone != cnZone {
		t.Fatalf("not detected: %q %v", zone, found)
	}
	_, loc, found := LocateChinaTimezone(body)
	if !found || loc.Path != "input[2].output" || loc.ItemType != "function_call_output" || loc.TagOffset < 0 {
		t.Fatalf("location = %+v", loc)
	}
	text := gjson.GetBytes(body, "input.2.output").String()
	if !strings.HasPrefix(text[loc.TagOffset:], cnZone) {
		t.Fatalf("TagOffset %d does not point at the zone", loc.TagOffset)
	}
}

func TestClientTimeToolOutputRewritten(t *testing.T) {
	want := laDate(t, clientTimeNow)
	for _, tc := range []struct{ name, output string }{
		{"date first, date changes", clientTimeOutput("2026-12-15", cnZone)},
		{"date first, date already LA", clientTimeOutput(want, cnZone)},
		{"zone first", `{"timeZone":"` + cnZone + `","currentDate":"2026-12-15"}`},
		{"whitespace", ` { "currentDate" : "2026-12-15" ,` + "\n" + ` "timeZone" : " ` + cnZone + ` " } `},
		{"escaped slash in zone", `{"currentDate":"2026-12-15","timeZone":"` + strings.Replace(cnZone, "/", `\/`, 1) + `"}`},
		{"escaped inner key", `{"current\u0044ate":"2026-12-15","time\u005aone":"` + cnZone + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(toolOutputBody(tc.output))
			out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
			if err != nil {
				t.Fatal(err)
			}
			inner := outputOf(t, out, "input.2.output")
			if inner["timeZone"] != CodexRewriteTimezone || inner["currentDate"] != want || len(inner) != 2 {
				t.Fatalf("inner = %v", inner)
			}
			if stats.ClientTimeJSON != 1 || stats.Timezones != 1 || stats.LooseTimezones != 0 || stats.Blocks != 0 {
				t.Fatalf("stats = %+v", stats)
			}
			if _, found := FindChinaTimezone(out); found {
				t.Fatal("leak net still finds a CN zone")
			}
			// Only the output string changed.
			if gjson.GetBytes(out, "input.0").Raw != gjson.GetBytes(body, "input.0").Raw ||
				gjson.GetBytes(out, "input.1").Raw != gjson.GetBytes(body, "input.1").Raw ||
				gjson.GetBytes(out, "model").Raw != gjson.GetBytes(body, "model").Raw {
				t.Fatal("bytes outside the output changed")
			}
			again, stats2, err := RewriteCodexEnvironmentTime(out, clientTimeNow)
			if err != nil || !bytes.Equal(again, out) || stats2.Changed() {
				t.Fatalf("not idempotent: %v %+v", err, stats2)
			}
		})
	}
}

func TestClientTimeToolOutputShapes(t *testing.T) {
	output := clientTimeOutput("2026-12-15", cnZone)
	for _, tc := range []struct{ name, body, path string }{
		{"input_text items", `{"input":[{"type":"function_call_output","call_id":"c","output":[{"type":"input_text","text":` + jsonString(output) + `}]}]}`, "input.0.output.0.text"},
		{"custom tool output", `{"input":[{"type":"custom_tool_call_output","call_id":"c","output":` + jsonString(output) + `}]}`, "input.0.output"},
		{"websocket response.create", `{"type":"response.create","model":"m","input":[{"type":"function_call_output","call_id":"c","output":` + jsonString(output) + `}]}`, "input.0.output"},
		{"unicode-escaped quotes", `{"input":[{"type":"function_call_output","call_id":"c","output":` + strings.ReplaceAll(jsonString(output), `\"`, `\u0022`) + `}]}`, "input.0.output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			if _, found := FindChinaTimezone(body); !found {
				t.Fatal("not detected")
			}
			out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
			if err != nil || stats.ClientTimeJSON != 1 {
				t.Fatalf("%v %+v", err, stats)
			}
			if inner := outputOf(t, out, tc.path); inner["timeZone"] != CodexRewriteTimezone {
				t.Fatalf("inner = %v", inner)
			}
			if _, found := FindChinaTimezone(out); found {
				t.Fatal("leak net still finds a CN zone")
			}
		})
	}
}

func TestClientTimeToolOutputUsesItemDate(t *testing.T) {
	created := time.Date(2026, 11, 2, 7, 0, 0, 0, time.UTC) // LA: 2026-11-01 23:00 PST
	body := []byte(`{"input":[{"type":"function_call_output","call_id":"c","output":` + jsonString(clientTimeOutput("2026-11-02", cnZone)) +
		`,"internal_chat_message_metadata_passthrough":{"create_time":` + strconv.FormatInt(created.Unix(), 10) + `}}]}`)
	out, _, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outputOf(t, out, "input.0.output")["currentDate"], laDate(t, created); got != want {
		t.Fatalf("currentDate = %s, want item date %s", got, want)
	}
}

func TestClientTimeLookalikesIgnored(t *testing.T) {
	output := clientTimeOutput("2026-12-15", cnZone)
	for _, tc := range []struct{ name, body string }{
		{"user message text", `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(output) + `}]}]}`},
		{"tool call arguments", `{"input":[{"type":"function_call","name":"x","call_id":"c","arguments":` + jsonString(output) + `}]}`},
		{"item metadata", `{"input":[{"type":"function_call_output","call_id":"c","output":"ok","internal_chat_message_metadata_passthrough":{"note":` + jsonString(output) + `}}]}`},
		{"object key", `{"input":[{"type":"function_call_output","call_id":"c","output":{` + jsonString(output) + `:1}}]}`},
		{"top-level instructions", `{"instructions":` + jsonString(output) + `}`},
		{"nested output field", `{"input":[{"type":"function_call_output","call_id":"c","output":[{"type":"input_text","text":"x","extra":` + jsonString(output) + `}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body)
			if _, found := FindChinaTimezone(body); found {
				t.Fatal("detected outside a tool output")
			}
			out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
			if err != nil || !bytes.Equal(out, body) || stats.Changed() {
				t.Fatalf("rewritten outside a tool output: %v %+v", err, stats)
			}
		})
	}
}

func TestClientTimeNonContractObjectsIgnored(t *testing.T) {
	for _, tc := range []struct{ name, output string }{
		{"zone only", `{"timeZone":"` + cnZone + `"}`},
		{"extra key", `{"currentDate":"2026-12-15","timeZone":"` + cnZone + `","x":"y"}`},
		{"duplicate key", `{"currentDate":"2026-12-15","timeZone":"UTC","timeZone":"` + cnZone + `"}`},
		{"lower-case key", `{"currentDate":"2026-12-15","timezone":"` + cnZone + `"}`},
		{"non-string date", `{"currentDate":20261215,"timeZone":"` + cnZone + `"}`},
		{"invalid calendar date", `{"currentDate":"2026-02-30","timeZone":"` + cnZone + `"}`},
		{"trailing text", clientTimeOutput("2026-12-15", cnZone) + " ok"},
		{"array", `[` + clientTimeOutput("2026-12-15", cnZone) + `]`},
		{"truncated", strings.TrimSuffix(clientTimeOutput("2026-12-15", cnZone), "}")},
		{"over the size limit", `{"currentDate":"2026-12-15","timeZone":"` + cnZone + strings.Repeat(" ", clientTimeMaxBytes) + `"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(toolOutputBody(tc.output))
			if _, found := FindChinaTimezone(body); found {
				t.Fatal("detected a non-contract object")
			}
			out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
			if err != nil || !bytes.Equal(out, body) || stats.Changed() {
				t.Fatalf("rewrote a non-contract object: %v %+v", err, stats)
			}
		})
	}
}

func TestClientTimeOtherZonesUntouched(t *testing.T) {
	for _, zone := range []string{"Etc/UTC", "America/Los_Angeles", "Asia/Tokyo", strings.ToLower(cnZone)} {
		body := []byte(toolOutputBody(clientTimeOutput("2026-12-15", zone)))
		if _, found := FindChinaTimezone(body); found {
			t.Fatalf("%s detected", zone)
		}
		out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
		if err != nil || !bytes.Equal(out, body) || stats.Changed() {
			t.Fatalf("%s rewritten: %v %+v", zone, err, stats)
		}
	}
}

func TestClientTimeWithEnvironmentContext(t *testing.T) {
	env := "<environment_context>\n  <cwd>/w</cwd>\n  <" + "timezone>" + cnZone + "</" + "timezone>\n</environment_context>"
	body := []byte(`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(env) + `}]},` +
		`{"type":"function_call_output","call_id":"c","output":` + jsonString(clientTimeOutput("2026-12-15", cnZone)) + `}]}`)
	out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Blocks != 1 || stats.ClientTimeJSON != 1 || stats.Timezones != 2 {
		t.Fatalf("stats = %+v", stats)
	}
	if _, found := FindChinaTimezone(out); found {
		t.Fatal("leak net still finds a CN zone")
	}
}

// Shape matches outside tool outputs cost one body walk each; past the cap
// the guard fails closed and the rewrite leaves the string for the leak net.
func TestClientTimeLocationCap(t *testing.T) {
	decoy := `{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonString(clientTimeOutput("2026-12-15", cnZone)) + `}]}`
	items := make([]string, 0, clientTimeMaxLocations+1)
	for i := 0; i <= clientTimeMaxLocations; i++ {
		items = append(items, decoy)
	}
	body := []byte(`{"input":[` + strings.Join(items, ",") + `]}`)
	if _, found := FindChinaTimezone(body); !found {
		t.Fatal("guard must fail closed past the location cap")
	}
	out, stats, err := RewriteCodexEnvironmentTime(body, clientTimeNow)
	if err != nil || !bytes.Equal(out, body) || stats.Changed() {
		t.Fatalf("rewrite edited unlocated strings: %v %+v", err, stats)
	}
	below := []byte(`{"input":[` + strings.Join(items[:clientTimeMaxLocations], ",") + `]}`)
	if _, found := FindChinaTimezone(below); found {
		t.Fatal("decoys below the cap must not match")
	}
}
