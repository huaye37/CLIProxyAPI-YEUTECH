package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	auth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	execution "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	translator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestOpenAICompatResponsesPreservesSSEFrameBoundaries(t *testing.T) {
	events := []string{
		`{"type":"response.created","response":{"id":"resp_compact","output":[]}}`,
		`{"type":"response.in_progress","response":{"id":"resp_compact","output":[]}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"compaction","id":"cmp_test","encrypted_content":"fixture"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"compaction","id":"cmp_test","encrypted_content":"fixture"}}`,
		`{"type":"response.completed","response":{"id":"resp_compact","status":"completed","output":[{"type":"compaction","id":"cmp_test","encrypted_content":"fixture"}]}}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
		}
	}))
	defer srv.Close()
	cfg := &config.Config{OpenAICompatibility: []config.OpenAICompatibility{{Name: "web", WireAPI: "responses", BaseURL: srv.URL}}}
	e := NewOpenAICompatExecutor("web", cfg)
	a := &auth.Auth{Provider: "web", Attributes: map[string]string{"base_url": srv.URL, "compat_name": "web"}}
	req := execution.Request{Model: "test", Payload: []byte(`{"model":"test","input":[{"type":"compaction_trigger"}],"stream":true}`)}
	result, err := e.ExecuteStream(context.Background(), a, req, execution.Options{SourceFormat: translator.FormatOpenAIResponse, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	var buffered strings.Builder
	for chunk := range result.Chunks {
		if chunk.Err != nil {
			t.Fatal(chunk.Err)
		}
		if !strings.HasSuffix(string(chunk.Payload), "\n\n") {
			t.Errorf("native Responses chunk lacks SSE frame boundary: %q", chunk.Payload)
		}
		// Bootstrap retries concatenate control events before delivering the first payload.
		buffered.Write(chunk.Payload)
	}
	frames := strings.Split(strings.TrimSuffix(buffered.String(), "\n\n"), "\n\n")
	if len(frames) != len(events) {
		t.Fatalf("buffered stream has %d frames, want %d", len(frames), len(events))
	}
	for i, frame := range frames {
		payload := strings.TrimPrefix(frame, "data: ")
		if !json.Valid([]byte(payload)) || payload != events[i] {
			t.Errorf("frame %d changed or became invalid: %q", i, frame)
		}
	}
}

func TestNativeResponsesCompactionTriggerPreservesOpaqueInput(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/responses" || ojson.GetBytes(body, "input.0.encrypted_content").String() != "native-state" || ojson.GetBytes(body, "input.1.type").String() != "compaction_trigger" {
					t.Errorf("native compaction protocol was changed: path=%s", r.URL.Path)
				}
				payload := `{"id":"native-compacted","object":"response","status":"completed","output":[{"type":"compaction","encrypted_content":"next-native-state"}]}`
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":"+payload+"}\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, payload)
				}
			}))
			defer srv.Close()
			cfg := &config.Config{OpenAICompatibility: []config.OpenAICompatibility{{Name: "native", WireAPI: "responses", BaseURL: srv.URL}}}
			e := NewOpenAICompatExecutor("native", cfg)
			a := &auth.Auth{Provider: "native", Attributes: map[string]string{"base_url": srv.URL, "compat_name": "native"}}
			req := execution.Request{Model: "test", Payload: []byte(`{"model":"test","input":[{"type":"compaction","encrypted_content":"native-state"},{"type":"compaction_trigger"}]}`)}
			opts := execution.Options{SourceFormat: translator.FormatOpenAIResponse, Stream: stream}
			if stream {
				result, err := e.ExecuteStream(context.Background(), a, req, opts)
				if err != nil {
					t.Fatal(err)
				}
				var output strings.Builder
				for chunk := range result.Chunks {
					if chunk.Err != nil {
						t.Fatal(chunk.Err)
					}
					output.Write(chunk.Payload)
				}
				if !strings.Contains(output.String(), "next-native-state") {
					t.Fatal("native output lost")
				}
			} else {
				result, err := e.Execute(context.Background(), a, req, opts)
				if err != nil {
					t.Fatal(err)
				}
				if ojson.GetBytes(result.Payload, "output.0.encrypted_content").String() != "next-native-state" {
					t.Fatal("native output lost")
				}
			}
		})
	}
}

func TestOpenAICompatResponsesWireProtocol(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.URL.Path != "/responses" {
					t.Errorf("path=%s", r.URL.Path)
				}
				if got := ojson.GetBytesNoCopy(body, "tools.0.tools.0.parameters.properties.timeout_ms.type").String(); got != "number" {
					t.Errorf("reserved wait_agent schema changed: %q", got)
				}
				if ojson.GetBytesNoCopy(body, "stream_options").Exists() {
					t.Error("Responses request must not contain Chat Completions stream_options")
				}
				if !ojson.GetBytesNoCopy(body, "input").Exists() || !strings.Contains(string(body), "call_echo") {
					t.Errorf("lost tool transcript: %s", body)
				}
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[]}}\n\n")
				} else {
					io.WriteString(w, `{"id":"resp_test","object":"response","status":"completed","output":[]}`)
				}
			}))
			defer srv.Close()
			cfg := &config.Config{OpenAICompatibility: []config.OpenAICompatibility{{Name: "web", WireAPI: "responses", BaseURL: srv.URL}}}
			e := NewOpenAICompatExecutor("web", cfg)
			a := &auth.Auth{Provider: "web", Attributes: map[string]string{"base_url": srv.URL, "compat_name": "web"}}
			req := execution.Request{Model: "chatgpt-web", Payload: []byte(`{"model":"chatgpt-web","tools":[{"type":"namespace","name":"collaboration","tools":[{"type":"function","name":"wait_agent","parameters":{"type":"object","properties":{"timeout_ms":{"type":"number"}}}}]}],"input":[{"type":"function_call","call_id":"call_echo","name":"echo","arguments":"{}"},{"type":"function_call_output","call_id":"call_echo","output":"ok"}]}`)}
			opts := execution.Options{SourceFormat: translator.FormatOpenAIResponse, Stream: stream}
			opts.Headers = http.Header{"User-Agent": {"codex_cli_rs/0.171.0"}}
			if stream {
				result, err := e.ExecuteStream(context.Background(), a, req, opts)
				if err != nil {
					t.Fatal(err)
				}
				var output strings.Builder
				for chunk := range result.Chunks {
					if chunk.Err != nil {
						t.Fatal(chunk.Err)
					}
					output.Write(chunk.Payload)
				}
				if !strings.Contains(output.String(), "response.completed") {
					t.Fatal(output.String())
				}
			} else {
				_, err := e.Execute(context.Background(), a, req, opts)
				if err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestOpenAICompatResponsesOptimizesAndRestoresCodexMultiAgentV2(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, errRead := io.ReadAll(r.Body)
				if errRead != nil {
					t.Fatalf("read request body: %v", errRead)
				}
				gotBody = body
				if got := ojson.GetBytesNoCopy(body, "tools.0.name").String(); got != "collaboration-optimize" {
					t.Errorf("upstream collaboration namespace = %q, want collaboration-optimize", got)
				}
				for _, idx := range []string{"0", "1", "2"} {
					if ojson.GetBytesNoCopy(body, "tools.0.tools."+idx+".parameters.properties.message.encrypted").Exists() {
						t.Errorf("tools.0.tools.%s message.encrypted should be stripped", idx)
					}
				}
				callItem := `{"type":"function_call","id":"fc_1","call_id":"call_1","namespace":"collaboration-optimize","name":"followup_task","arguments":"{\"target\":\"worker_1\",\"message\":\"hi\"}"}`
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":"+callItem+"}\n\n")
					_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ma\",\"status\":\"completed\",\"output\":["+callItem+"]}}\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"id":"resp_ma","object":"response","status":"completed","output":[`+callItem+`]}`)
				}
			}))
			defer srv.Close()

			cfg := &config.Config{
				SDKConfig: config.SDKConfig{
					Client: config.ClientConfig{
						Codex: config.CodexClientConfig{
							OptimizeMultiAgentV2: true,
						},
					},
				},
				OpenAICompatibility: []config.OpenAICompatibility{{
					Name:    "OpenAI API",
					WireAPI: "responses",
					BaseURL: srv.URL,
				}},
			}
			e := NewOpenAICompatExecutor("openai-compatible-openai api", cfg)
			a := &auth.Auth{
				Provider: "openai-compatible-openai api",
				Attributes: map[string]string{
					"api_key":     "test-key",
					"base_url":    srv.URL,
					"compat_name": "OpenAI API",
				},
			}
			req := execution.Request{
				Model: "gpt-6.2-astra",
				Payload: []byte(`{
					"model": "gpt-6.2-astra",
					"tools": [{
						"type": "namespace",
						"name": "collaboration",
						"tools": [
							{"type": "function", "name": "spawn_agent", "description": "Spawns an agent.", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}}}},
							{"type": "function", "name": "send_message", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}}}},
							{"type": "function", "name": "followup_task", "parameters": {"type": "object", "properties": {"message": {"type": "string", "encrypted": true}}}}
						]
					}],
					"input": [{"type": "message", "role": "user", "content": "hi"}]
				}`),
			}
			opts := execution.Options{
				SourceFormat: translator.FormatOpenAIResponse,
				Stream:       stream,
				Headers:      http.Header{"User-Agent": {"Codex Desktop/0.171.0-alpha.13.2"}},
			}
			if stream {
				result, err := e.ExecuteStream(context.Background(), a, req, opts)
				if err != nil {
					t.Fatalf("ExecuteStream() error = %v", err)
				}
				var output strings.Builder
				for chunk := range result.Chunks {
					if chunk.Err != nil {
						t.Fatalf("stream chunk error = %v", chunk.Err)
					}
					output.Write(chunk.Payload)
				}
				out := output.String()
				if strings.Contains(out, "collaboration-optimize") {
					t.Fatalf("restored stream still contains collaboration-optimize: %s", out)
				}
				if !strings.Contains(out, `"namespace":"collaboration"`) {
					t.Fatalf("restored stream missing collaboration namespace: %s", out)
				}
			} else {
				resp, err := e.Execute(context.Background(), a, req, opts)
				if err != nil {
					t.Fatalf("Execute() error = %v", err)
				}
				if got := ojson.GetBytesNoCopy(resp.Payload, "output.0.namespace").String(); got != "collaboration" {
					t.Fatalf("restored output.0.namespace = %q, want collaboration (payload=%s)", got, string(resp.Payload))
				}
			}
			if len(gotBody) == 0 {
				t.Fatal("upstream server did not receive request")
			}
		})
	}
}
