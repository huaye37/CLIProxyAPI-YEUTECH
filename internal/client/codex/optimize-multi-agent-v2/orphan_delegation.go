package multiagentv2

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

const (
	codexAppNamespace            = "codex_app"
	codexCreateThreadName        = "create_thread"
	codexSendMessageToThreadName = "send_message_to_thread"
	codexAppCreateThreadTool     = "codex_app__create_thread"
	codexAppSendMessageTool      = "codex_app__send_message_to_thread"
)

// RewriteCodexOrphanDelegationInput converts orphan Codex delegation outputs into
// standard user messages when orphan delegation compatibility is enabled. Codex
// does not forward the source task's subagent header to a destination task, so the
// exact delegation tool identity and absence of a matching call are the guardrails.
func RewriteCodexOrphanDelegationInput(ctx context.Context, headers http.Header, payload []byte, enabled bool) []byte {
	if !enabled || len(payload) == 0 {
		return payload
	}
	doc := ojson.NewDoc(payload)
	if !RewriteCodexOrphanDelegationInputDoc(doc, ctx, headers, enabled) {
		return payload
	}
	return doc.Bytes()
}

// RewriteCodexOrphanDelegationInputDoc converts orphan Codex delegation outputs in doc
// into standard user messages in place.
func RewriteCodexOrphanDelegationInputDoc(doc *ojson.Doc, ctx context.Context, headers http.Header, enabled bool) bool {
	_, changed := RewriteCodexOrphanDelegationInputDocWithItems(doc, nil, ctx, headers, enabled)
	return changed
}

// RewriteCodexOrphanDelegationInputDocWithItems behaves like
// RewriteCodexOrphanDelegationInputDoc while reusing and refreshing inputItems.
func RewriteCodexOrphanDelegationInputDocWithItems(doc *ojson.Doc, inputItems []ojson.Result, ctx context.Context, headers http.Header, enabled bool) ([]ojson.Result, bool) {
	if !enabled || doc == nil || doc.Len() == 0 {
		return inputItems, false
	}

	callerSupplied := inputItems != nil
	items := inputItems
	if !callerSupplied {
		input := doc.Get("input")
		if !input.IsArray() {
			return nil, false
		}
		items = input.Array()
	}

	availableCalls := make(map[string]int)
	for _, item := range items {
		if item.Get("type").String() == "function_call" {
			callID := item.Get("call_id").String()
			if strings.TrimSpace(callID) != "" {
				availableCalls[callID]++
			}
		}
	}

	changed := false
	for itemIndex, item := range items {
		if item.Get("type").String() != "function_call_output" {
			continue
		}

		callID := item.Get("call_id").String()
		if strings.TrimSpace(callID) != "" && availableCalls[callID] > 0 {
			// Paired with a function call in the same request; consume and preserve.
			availableCalls[callID]--
			continue
		}

		toolLabel, isTarget := matchCodexDelegationTool(item)
		if !isTarget {
			continue
		}

		// Orphan delegation output: downgrade to user message preserving exact output.
		itemPath := fmt.Sprintf("input.%d", itemIndex)
		fullText := buildCodexOrphanUserMessageText(toolLabel, item.Get("output"))
		if errSet := doc.SetRawBytes(itemPath, []byte(`{"type":"message","role":"user","content":[{"type":"input_text","text":""}]}`)); errSet != nil {
			return nil, false
		}
		if errSet := doc.Set(itemPath+".content.0.text", fullText); errSet != nil {
			return nil, false
		}
		items[itemIndex] = doc.Get(itemPath)
		changed = true
	}

	if !changed && !callerSupplied {
		return nil, false
	}
	return items, changed
}

func matchCodexDelegationTool(item ojson.Result) (string, bool) {
	if item.Get("namespace").String() != codexAppNamespace {
		return "", false
	}

	switch item.Get("name").String() {
	case codexCreateThreadName:
		return codexAppCreateThreadTool, true
	case codexSendMessageToThreadName:
		return codexAppSendMessageTool, true
	default:
		return "", false
	}
}

func buildCodexOrphanUserMessageText(toolLabel string, output ojson.Result) string {
	outputText := ""
	if output.Exists() {
		if output.Type == ojson.String {
			outputText = output.String()
		} else {
			outputText = output.Raw
		}
	}

	return fmt.Sprintf("Tool output from %s:\n%s", toolLabel, outputText)
}
