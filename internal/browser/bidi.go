package browser

import (
	"encoding/json"
	"errors"
	"fmt"
)

// BiDi drives Firefox through WebDriver BiDi.
type BiDi struct {
	t       Transport
	context string
}

// ConnectBiDi starts a session and picks the first top-level browsing
// context.
func ConnectBiDi(t Transport) (*BiDi, error) {
	if _, err := t.Call("session.new", map[string]any{"capabilities": map[string]any{}}, ""); err != nil {
		return nil, err
	}
	raw, err := t.Call("browsingContext.getTree", map[string]any{"maxDepth": 0}, "")
	if err != nil {
		return nil, err
	}
	var tree struct {
		Contexts []struct {
			Context string `json:"context"`
		} `json:"contexts"`
	}
	if json.Unmarshal(raw, &tree) != nil || len(tree.Contexts) == 0 || tree.Contexts[0].Context == "" {
		return nil, errors.New("Firefox returned no browsing context")
	}
	return &BiDi{t: t, context: tree.Contexts[0].Context}, nil
}

func (b *BiDi) call(method string, params any) (json.RawMessage, error) {
	return b.t.Call(method, params, "")
}

func (b *BiDi) Navigate(url string) error {
	_, err := b.call("browsingContext.navigate", map[string]any{
		"context": b.context, "url": url, "wait": "none",
	})
	return err
}

func (b *BiDi) Evaluate(expression string) (string, error) {
	raw, err := b.call("script.evaluate", map[string]any{
		"expression":      expression,
		"target":          map[string]any{"context": b.context},
		"awaitPromise":    true,
		"resultOwnership": "none",
		"userActivation":  true,
	})
	if err != nil {
		return "", err
	}
	var result struct {
		Type   string `json:"type"`
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("script.evaluate: %w", err)
	}
	if result.Type == "exception" {
		return "", errors.New("page script raised an exception")
	}
	var text string
	if result.Result.Type != "string" || json.Unmarshal(result.Result.Value, &text) != nil {
		return "", errors.New("page script did not return text")
	}
	return text, nil
}

// WebDriver key values (WebDriver spec, "keyboard actions").
var bidiKeys = map[Key]struct {
	value string
	shift bool
}{
	KeyPlayPause:  {value: "k"},
	KeyFullscreen: {value: "f"},
	KeySpace:      {value: " "},
	KeyUp:         {value: "\uE013"},
	KeyDown:       {value: "\uE015"},
	KeyLeft:       {value: "\uE012"},
	KeyRight:      {value: "\uE014"},
	KeyEnter:      {value: "\uE007"},
	KeyNext:       {value: "N", shift: true},
	KeyPrevious:   {value: "P", shift: true},
}

const bidiShift = "\uE008"

// BiDiKeyActions returns the key action sequence for one key press.
func BiDiKeyActions(key Key) ([]map[string]any, error) {
	k, ok := bidiKeys[key]
	if !ok {
		return nil, fmt.Errorf("unknown key %d", key)
	}
	var actions []map[string]any
	if k.shift {
		actions = append(actions, map[string]any{"type": "keyDown", "value": bidiShift})
	}
	actions = append(actions,
		map[string]any{"type": "keyDown", "value": k.value},
		map[string]any{"type": "keyUp", "value": k.value})
	if k.shift {
		actions = append(actions, map[string]any{"type": "keyUp", "value": bidiShift})
	}
	return actions, nil
}

func (b *BiDi) Press(key Key) error {
	actions, err := BiDiKeyActions(key)
	if err != nil {
		return err
	}
	_, err = b.call("input.performActions", map[string]any{
		"context": b.context,
		"actions": []any{map[string]any{"type": "key", "id": "couchmote-keyboard", "actions": actions}},
	})
	return err
}

// Back uses the page's own history. Firefox's browsingContext.traverseHistory
// waits for a history update that YouTube's single-page navigation does
// not always deliver within its timeout.
func (b *BiDi) Back() error {
	_, err := b.Evaluate(backScript)
	return err
}

const backScript = `(() => { history.back(); return "back"; })()`

func (b *BiDi) Activate() error {
	_, err := b.call("browsingContext.activate", map[string]any{"context": b.context})
	return err
}

func (b *BiDi) Ping() error {
	_, err := b.call("session.status", nil)
	return err
}

func (b *BiDi) CloseBrowser() error {
	_, err := b.call("browser.close", nil)
	return err
}

func (b *BiDi) Close() error { return b.t.Close() }
