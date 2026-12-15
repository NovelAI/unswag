package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"example.com/petstore/api"
	"example.com/petstore/api/docs"
)

// TestDocsInBrowser drives the generated docs page in a real browser over
// the W3C WebDriver protocol: collapsing, schema trees, examples, the
// Authorize dialog, and Try it out against the real handlers. It runs when
// UNSWAG_WEBDRIVER holds a WebDriver URL (chromedriver or safaridriver);
// UNSWAG_WEBDRIVER_BROWSER is "chrome" (headless) or "safari".
func TestDocsInBrowser(t *testing.T) {
	driver := os.Getenv("UNSWAG_WEBDRIVER")
	if driver == "" {
		t.Skip("set UNSWAG_WEBDRIVER to a WebDriver URL to run the browser test")
	}
	mux := http.NewServeMux()
	mux.Handle("/", api.NewHandler())
	mux.Handle("/docs/", http.StripPrefix("/docs", docs.Handler()))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	b := newBrowser(t, driver, os.Getenv("UNSWAG_WEBDRIVER_BROWSER"))
	defer b.quit()

	b.open(srv.URL + "/docs/")
	b.waitTrue(`return document.documentElement.classList.contains("ready")`)

	// Operations start collapsed; a click opens one and records it in the URL.
	if b.eval(`return getComputedStyle(document.querySelector("#op-ListPets .op-body")).display`) != "none" {
		t.Fatal("operations are not collapsed with JavaScript on")
	}
	b.click("#op-CreatePet .op-head")
	b.waitTrue(`return getComputedStyle(document.querySelector("#op-CreatePet .op-body")).display !== "none"`)
	if got := b.eval(`return location.hash`); got != "#op-CreatePet" {
		t.Errorf("hash after opening: %v", got)
	}

	// The request body is a schema tree with an Example tab.
	b.waitTrue(`return !!document.querySelector("#op-CreatePet .tree .row")`)
	b.click("#op-CreatePet .tabs button:last-child")
	if ex := b.eval(`return document.querySelector("#op-CreatePet .schema pre.example").textContent`).(string); !strings.Contains(ex, `"species": "dog"`) {
		t.Errorf("example body: %s", ex)
	}

	// Nested rows expand on click: Pet.owner -> Owner.email.
	b.click("#op-GetPet .op-head")
	b.waitTrue(`return !!document.querySelector("#op-GetPet .tree .row")`)
	b.eval(`for (const r of document.querySelectorAll("#op-GetPet .tree .row")) { if (r.querySelector(".k") && r.querySelector(".k").firstChild.textContent === "owner") { r.click(); break } } return null`)
	b.waitTrue(`return [...document.querySelectorAll("#op-GetPet .tree .kids .k")].some(k => k.textContent.startsWith("email"))`)

	// Try it out without credentials is a 401.
	b.click("#op-CreatePet .try-toggle")
	b.click("#op-CreatePet .execute")
	b.waitTrue(`const s = document.querySelector("#op-CreatePet .status"); return !!s && s.textContent.startsWith("401")`)

	// Log in through the form-encoded Login operation, then authorize.
	b.click("#op-Login .op-head")
	b.waitTrue(`return !!document.querySelector("#op-Login .try-toggle")`)
	b.click("#op-Login .try-toggle")
	b.fill(`#op-Login [data-form="username"]`, "ann")
	b.fill(`#op-Login [data-form="password"]`, "hunter2")
	b.click("#op-Login .execute")
	b.waitTrue(`const s = document.querySelector("#op-Login .status"); return !!s && s.textContent.startsWith("200")`)
	token := b.eval(`return JSON.parse(document.querySelector("#op-Login .response-body").textContent).token`).(string)

	b.click("#authorize")
	b.fill(`dialog [data-scheme="ApiKeyAuth"]`, "Bearer "+token)
	b.click("dialog .primary")
	b.waitTrue(`return document.querySelector("#authorize").classList.contains("on")`)

	b.click("#op-CreatePet .execute")
	b.waitTrue(`const s = document.querySelector("#op-CreatePet .status"); return !!s && s.textContent.startsWith("201")`)
	if body := b.eval(`return document.querySelector("#op-CreatePet .response-body").textContent`).(string); !strings.Contains(body, `"name": "Rex"`) {
		t.Errorf("create response: %s", body)
	}
	if cmd := b.eval(`return document.querySelector("#op-CreatePet .curl").textContent`).(string); !strings.Contains(cmd, "-H 'Authorization: Bearer "+token+"'") {
		t.Errorf("curl command lacks the token: %s", cmd)
	}

	// A path parameter, then a binary response.
	b.click("#op-GetPet .try-toggle")
	b.fill(`#op-GetPet input[data-param="0"]`, "1")
	b.click("#op-GetPet .execute")
	b.waitTrue(`const s = document.querySelector("#op-GetPet .status"); return !!s && s.textContent.startsWith("200")`)
	b.click("#op-GetCard .op-head")
	b.waitTrue(`return !!document.querySelector("#op-GetCard .try-toggle")`)
	b.click("#op-GetCard .try-toggle")
	b.fill(`#op-GetCard input[data-param="0"]`, "1")
	b.eval(`const s = document.querySelector("#op-GetCard .accept"); s.value = "application/zip"; return null`)
	b.click("#op-GetCard .execute")
	b.waitTrue(`const r = document.querySelector("#op-GetCard .response-body"); return !!r && r.textContent.includes("application/zip")`)

	// The filter hides operations that do not match.
	b.fill("#filter", "photo")
	if n := b.eval(`return [...document.querySelectorAll("article.op")].filter(a => !a.hidden).length`); n != float64(2) {
		t.Errorf("filter left %v operations visible, want 2", n)
	}

	// A deep link opens its operation.
	b.open(srv.URL + "/docs/#op-removePet")
	b.waitTrue(`return document.querySelector("#op-removePet").classList.contains("open")`)
}

type browser struct {
	t       *testing.T
	base    string
	session string
}

func newBrowser(t *testing.T, driver, name string) *browser {
	caps := map[string]any{"browserName": "chrome", "goog:chromeOptions": map[string]any{"args": []string{"--headless=new", "--no-sandbox"}}}
	if name == "safari" {
		caps = map[string]any{"browserName": "safari"}
	}
	b := &browser{t: t, base: strings.TrimRight(driver, "/")}
	var out struct {
		SessionID string `json:"sessionId"`
	}
	b.call("POST", "/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": caps}}, &out)
	b.session = "/session/" + out.SessionID
	return b
}

func (b *browser) call(method, path string, body any, out any) {
	b.t.Helper()
	var r io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, b.base+path, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatalf("webdriver %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var env struct {
		Value json.RawMessage `json:"value"`
	}
	data, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(data, &env); err != nil || resp.StatusCode != 200 {
		b.t.Fatalf("webdriver %s %s: %d %s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		if err := json.Unmarshal(env.Value, out); err != nil {
			b.t.Fatalf("webdriver %s %s: %v: %s", method, path, err, env.Value)
		}
	}
}

func (b *browser) open(url string) { b.call("POST", b.session+"/url", map[string]any{"url": url}, nil) }

func (b *browser) eval(script string) any {
	b.t.Helper()
	var v any
	b.call("POST", b.session+"/execute/sync", map[string]any{"script": script, "args": []any{}}, &v)
	return v
}

func (b *browser) waitTrue(script string) {
	b.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b.eval(script) == true {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	b.t.Fatalf("timed out waiting for: %s", script)
}

func (b *browser) element(css string) string {
	b.t.Helper()
	var el map[string]string
	b.call("POST", b.session+"/element", map[string]any{"using": "css selector", "value": css}, &el)
	for _, id := range el {
		return id
	}
	b.t.Fatalf("no element %s", css)
	return ""
}

// click scrolls the element to the middle of the viewport first: WebDriver
// leaves an element that is already in view where it is, which can be under
// the sticky header, and the header then receives the click.
func (b *browser) click(css string) {
	b.t.Helper()
	id := b.element(css)
	b.call("POST", b.session+"/execute/sync", map[string]any{
		"script": `arguments[0].scrollIntoView({block: "center"})`,
		"args":   []any{map[string]any{"element-6066-11e4-a52e-4f735466cecf": id}},
	}, nil)
	b.call("POST", fmt.Sprintf("%s/element/%s/click", b.session, id), map[string]any{}, nil)
}

func (b *browser) fill(css, text string) {
	b.t.Helper()
	id := b.element(css)
	b.call("POST", fmt.Sprintf("%s/element/%s/clear", b.session, id), map[string]any{}, nil)
	b.call("POST", fmt.Sprintf("%s/element/%s/value", b.session, id), map[string]any{"text": text}, nil)
}

func (b *browser) quit() { b.call("DELETE", b.session, nil, nil) }
