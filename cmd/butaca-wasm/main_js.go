//go:build js

// Command butaca-wasm is the app for the demo site, run by its service
// worker (site/sw.js). The worker sets globalThis.butaca to
// {snapshot, ready, save} before running it; once the library is open, it
// adds butaca.serve(request) and calls ready(error).
//
//	request:  {method, url, headers: [[name, value]…], body, mode, tz}
//	response: {status, headers: [[name, value]…], body, saved}
//
// url is the whole URL, so the app's cross-origin protection compares the
// page's Origin with its real host. body is a Uint8Array. After a request
// that may have changed the library, and after a background job, the app
// copies the library out and passes it to save(db) at once, so the worker
// gets them in order; saved is that call's promise. Covers are files in
// /covers, which the worker's fs provides.
package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"syscall/js"
	_ "time/tzdata" // a browser has no zoneinfo for the visitor's time zone

	"github.com/mechie/butaca/internal/demosite"
)

var version = "dev"

func main() {
	ctx := context.Background()
	b := js.Global().Get("butaca")
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	s, err := demosite.Open(ctx, bytesFromJS(b.Get("snapshot")), demosite.Config{
		Version: version, Log: log, Providers: true, CoversDir: "/covers",
		Saved: func(lib []byte) { b.Call("save", bytesToJS(lib)) },
	})
	if err != nil {
		b.Call("ready", err.Error())
		return
	}
	b.Delete("snapshot")
	b.Set("serve", js.FuncOf(func(_ js.Value, args []js.Value) any {
		req := args[0]
		return promise(func() (js.Value, error) { return serve(ctx, s, req) })
	}))
	b.Call("ready", js.Null())
	s.Run(ctx)
	select {}
}

func serve(ctx context.Context, s *demosite.Server, req js.Value) (js.Value, error) {
	method := req.Get("method").String()
	var body []byte
	if v := req.Get("body"); v.Truthy() {
		body = bytesFromJS(v)
	}
	at := req.Get("url").String()
	if _, err := url.ParseRequestURI(at); err != nil { // "/100%", which NewRequest panics on
		o := js.Global().Get("Object").New()
		o.Set("status", http.StatusBadRequest)
		o.Set("headers", js.Global().Get("Array").New())
		o.Set("body", bytesToJS([]byte("400 Bad Request")))
		return o, nil
	}
	r := httptest.NewRequest(method, at, bytes.NewReader(body))
	hs := req.Get("headers")
	for i := range hs.Length() {
		r.Header.Add(hs.Index(i).Index(0).String(), hs.Index(i).Index(1).String())
	}
	res := s.Do(r, req.Get("mode").String(), req.Get("tz").String())
	var out bytes.Buffer
	out.ReadFrom(res.Body)

	o := js.Global().Get("Object").New()
	o.Set("status", res.StatusCode)
	headers := js.Global().Get("Array").New()
	for name, values := range res.Header {
		for _, v := range values {
			headers.Call("push", js.ValueOf([]any{name, v}))
		}
	}
	o.Set("headers", headers)
	o.Set("body", bytesToJS(out.Bytes()))
	if method != http.MethodGet && method != http.MethodHead {
		err := s.Save(ctx, func(lib []byte) { o.Set("saved", js.Global().Get("butaca").Call("save", bytesToJS(lib))) })
		if err != nil {
			return js.Undefined(), err
		}
	}
	return o, nil
}

// promise runs f off the JavaScript event loop, as js.FuncOf requires of
// anything that blocks. The Promise calls its executor before New
// returns, so the executor is released then.
func promise(f func() (js.Value, error)) js.Value {
	executor := js.FuncOf(func(_ js.Value, a []js.Value) any {
		resolve, reject := a[0], a[1]
		go func() {
			v, err := f()
			if err != nil {
				reject.Invoke(js.Global().Get("Error").New(err.Error()))
				return
			}
			resolve.Invoke(v)
		}()
		return nil
	})
	defer executor.Release()
	return js.Global().Get("Promise").New(executor)
}

func bytesFromJS(v js.Value) []byte {
	b := make([]byte, v.Get("length").Int())
	js.CopyBytesToGo(b, v)
	return b
}

func bytesToJS(b []byte) js.Value {
	a := js.Global().Get("Uint8Array").New(len(b))
	js.CopyBytesToJS(a, b)
	return a
}
