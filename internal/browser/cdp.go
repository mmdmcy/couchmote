package browser

import (
	"encoding/json"
	"errors"
	"fmt"
)

// CDP drives a Chromium-based browser (Edge, Chrome, Brave, Chromium)
// through the Chrome DevTools Protocol. It connects to the browser target
// and attaches to one page with a flat session.
type CDP struct {
	t       Transport
	session string
}

// ConnectCDP attaches to the first page target, creating one if needed.
func ConnectCDP(t Transport) (*CDP, error) {
	raw, err := t.Call("Target.getTargets", nil, "")
	if err != nil {
		return nil, err
	}
	var targets struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			URL      string `json:"url"`
		} `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &targets); err != nil {
		return nil, fmt.Errorf("Target.getTargets: %w", err)
	}
	// Prefer a page that is showing something over an empty tab.
	targetID := ""
	for _, info := range targets.TargetInfos {
		if info.Type != "page" {
			continue
		}
		if targetID == "" {
			targetID = info.TargetID
		}
		if info.URL != "" && info.URL != "about:blank" {
			targetID = info.TargetID
			break
		}
	}
	if targetID == "" {
		raw, err := t.Call("Target.createTarget", map[string]any{"url": "about:blank"}, "")
		if err != nil {
			return nil, err
		}
		var created struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(raw, &created) != nil || created.TargetID == "" {
			return nil, errors.New("Target.createTarget returned no target")
		}
		targetID = created.TargetID
	}
	raw, err = t.Call("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, "")
	if err != nil {
		return nil, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &attached) != nil || attached.SessionID == "" {
		return nil, errors.New("Target.attachToTarget returned no session")
	}
	return &CDP{t: t, session: attached.SessionID}, nil
}

func (c *CDP) call(method string, params any) (json.RawMessage, error) {
	return c.t.Call(method, params, c.session)
}

func (c *CDP) Navigate(url string) error {
	raw, err := c.call("Page.navigate", map[string]any{"url": url})
	if err != nil {
		return err
	}
	var result struct {
		ErrorText string `json:"errorText"`
	}
	if json.Unmarshal(raw, &result) == nil && result.ErrorText != "" {
		return fmt.Errorf("navigation failed: %s", result.ErrorText)
	}
	return nil
}

func (c *CDP) Evaluate(expression string) (string, error) {
	raw, err := c.call("Runtime.evaluate", map[string]any{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return "", err
	}
	var result struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("Runtime.evaluate: %w", err)
	}
	if result.ExceptionDetails != nil {
		return "", fmt.Errorf("page script raised an exception: %s", result.ExceptionDetails.Text)
	}
	var text string
	if result.Result.Type != "string" || json.Unmarshal(result.Result.Value, &text) != nil {
		return "", errors.New("page script did not return text")
	}
	return text, nil
}

// cdpKey is one Input.dispatchKeyEvent key description.
type cdpKey struct {
	key, code, text string
	vk              int
	shift           bool
}

var cdpKeys = map[Key]cdpKey{
	KeyPlayPause:  {key: "k", code: "KeyK", text: "k", vk: 75},
	KeyFullscreen: {key: "f", code: "KeyF", text: "f", vk: 70},
	KeySpace:      {key: " ", code: "Space", text: " ", vk: 32},
	KeyUp:         {key: "ArrowUp", code: "ArrowUp", vk: 38},
	KeyDown:       {key: "ArrowDown", code: "ArrowDown", vk: 40},
	KeyLeft:       {key: "ArrowLeft", code: "ArrowLeft", vk: 37},
	KeyRight:      {key: "ArrowRight", code: "ArrowRight", vk: 39},
	KeyEnter:      {key: "Enter", code: "Enter", text: "\r", vk: 13},
	KeyNext:       {key: "N", code: "KeyN", text: "N", vk: 78, shift: true},
	KeyPrevious:   {key: "P", code: "KeyP", text: "P", vk: 80, shift: true},
}

const cdpShiftModifier = 8

// CDPKeyEvents returns the Input.dispatchKeyEvent parameters for one key
// press, in order.
func CDPKeyEvents(key Key) ([]map[string]any, error) {
	k, ok := cdpKeys[key]
	if !ok {
		return nil, fmt.Errorf("unknown key %d", key)
	}
	modifiers := 0
	var events []map[string]any
	if k.shift {
		modifiers = cdpShiftModifier
		events = append(events, map[string]any{
			"type": "rawKeyDown", "key": "Shift", "code": "ShiftLeft",
			"windowsVirtualKeyCode": 16, "modifiers": modifiers,
		})
	}
	down := map[string]any{
		"type": "rawKeyDown", "key": k.key, "code": k.code,
		"windowsVirtualKeyCode": k.vk, "modifiers": modifiers,
	}
	if k.text != "" {
		down["type"] = "keyDown"
		down["text"] = k.text
		down["unmodifiedText"] = k.text
	}
	events = append(events, down, map[string]any{
		"type": "keyUp", "key": k.key, "code": k.code,
		"windowsVirtualKeyCode": k.vk, "modifiers": modifiers,
	})
	if k.shift {
		events = append(events, map[string]any{
			"type": "keyUp", "key": "Shift", "code": "ShiftLeft",
			"windowsVirtualKeyCode": 16, "modifiers": 0,
		})
	}
	return events, nil
}

func (c *CDP) Press(key Key) error {
	events, err := CDPKeyEvents(key)
	if err != nil {
		return err
	}
	for _, event := range events {
		if _, err := c.call("Input.dispatchKeyEvent", event); err != nil {
			return err
		}
	}
	return nil
}

func (c *CDP) Back() error {
	raw, err := c.call("Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var history struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(raw, &history); err != nil {
		return fmt.Errorf("Page.getNavigationHistory: %w", err)
	}
	if history.CurrentIndex <= 0 || history.CurrentIndex >= len(history.Entries) {
		return nil
	}
	_, err = c.call("Page.navigateToHistoryEntry", map[string]any{"entryId": history.Entries[history.CurrentIndex-1].ID})
	return err
}

func (c *CDP) Activate() error {
	_, err := c.call("Page.bringToFront", nil)
	return err
}

func (c *CDP) Ping() error {
	_, err := c.t.Call("Browser.getVersion", nil, "")
	return err
}

func (c *CDP) CloseBrowser() error {
	_, err := c.t.Call("Browser.close", nil, "")
	return err
}

func (c *CDP) Close() error { return c.t.Close() }
