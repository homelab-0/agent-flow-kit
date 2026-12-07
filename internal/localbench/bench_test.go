package localbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPromptSizeAndFresh(t *testing.T) {
	a, b := Prompt(4000), Prompt(4000)
	if a == b {
		t.Fatal("two prompts are the same; a prompt cache would skip the reading")
	}
	n := len(strings.Fields(a))
	if n < 3500 || n > 3900 {
		t.Fatalf("a 4000-token prompt has %d words; want about 3700", n)
	}
}

func TestOptionsBounds(t *testing.T) {
	o, err := Options{}.Fill()
	if err != nil || o.Prompt != DefaultPrompt || o.Gen != DefaultGen || o.Runs != DefaultRuns {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	for _, bad := range []Options{{Prompt: 10}, {Gen: 2}, {Runs: 50}, {Prompt: MaxPrompt + 1}} {
		if _, err := bad.Fill(); err == nil {
			t.Fatalf("%+v passed", bad)
		}
	}
}

func TestOllama(t *testing.T) {
	var asked []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		// 2000 prompt tokens in 1 s, 200 written in 4 s.
		fmt.Fprint(w, `{"response":"Once","done":false}`+"\n"+`{"response":"","done":true,"prompt_eval_count":2000,"prompt_eval_duration":1000000000,"eval_count":200,"eval_duration":4000000000}`+"\n")
	}))
	defer srv.Close()
	var said []string
	r, err := Run(context.Background(), srv.Client(), Target{Kind: Ollama, Base: srv.URL, Model: "qwen3:8b", Ctx: 8192, KeepAlive: "-1m"}, Options{Prompt: 2000, Gen: 200, Runs: 2}, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	if r.PromptTPS != 2000 || r.DecodeTPS != 50 || r.From != "engine" || len(r.Samples) != 2 || r.FirstMS <= 0 {
		t.Fatalf("%+v", r)
	}
	if len(asked) != 3 || len(said) != 3 {
		t.Fatalf("want a warm-up and 2 runs, got %d requests, %v", len(asked), said)
	}
	if asked[1]["stream"] != true || asked[1]["keep_alive"] != "-1m" {
		t.Fatalf("body %v", asked[1])
	}
	opts := asked[1]["options"].(map[string]any)
	if opts["num_ctx"].(float64) != 8192 || opts["num_predict"].(float64) != 200 {
		t.Fatalf("options %v", opts)
	}
	if !strings.Contains(r.Text(), "50 tok/s writing, 2000 tok/s reading a 2000-token prompt") {
		t.Fatal(r.Text())
	}
}

func TestOllamaStopsEarly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"done":true,"prompt_eval_count":100,"prompt_eval_duration":1000000,"eval_count":3,"eval_duration":1000000}`)
	}))
	defer srv.Close()
	_, err := Run(context.Background(), srv.Client(), Target{Kind: Ollama, Base: srv.URL, Model: "m"}, Options{}, nil)
	if err == nil || !strings.Contains(err.Error(), "stopped after 3 tokens") {
		t.Fatal(err)
	}
}

func TestOllamaError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"model \"x\" not found\u001b[31m"}`)
	}))
	defer srv.Close()
	_, err := Run(context.Background(), srv.Client(), Target{Kind: Ollama, Base: srv.URL, Model: "x"}, Options{}, nil)
	if err == nil || !strings.Contains(err.Error(), `model "x" not found`) || strings.Contains(err.Error(), "\x1b") {
		t.Fatal(err)
	}
}

// llama.cpp sends its own timings in the last chunk.
func TestOpenAILlamaTimings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["ignore_eos"] != true || body["stream"] != true {
			t.Errorf("body %v", body)
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Once\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4000,\"completion_tokens\":256},\"timings\":{\"prompt_n\":4000,\"prompt_ms\":2000,\"predicted_n\":256,\"predicted_ms\":3200}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	r, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{Runs: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.PromptTPS != 2000 || r.DecodeTPS != 80 || r.From != "engine" || r.FirstMS <= 0 {
		t.Fatalf("%+v", r)
	}
}

// A prompt mostly from llama.cpp's cache gives no reading figure.
func TestOpenAICachedPrompt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4000,\"completion_tokens\":256},\"timings\":{\"prompt_n\":10,\"prompt_ms\":5,\"predicted_n\":256,\"predicted_ms\":3200}}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	r, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{Runs: 1}, nil)
	if err != nil || r.PromptTPS != 0 || r.DecodeTPS != 80 || !strings.Contains(r.Text(), "no reading figure") {
		t.Fatalf("%+v %v", r, err)
	}
}

// vLLM and SGLang: no timings, so AFK times the stream; a server that
// refuses ignore_eos is asked again without it.
func TestOpenAIClockAndRetry(t *testing.T) {
	calls, plain := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["ignore_eos"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"unknown field ignore_eos"}}`)
			return
		}
		plain++
		fl := w.(http.Flusher)
		for i := 0; i < 40; i++ {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"t\"}}]}\n\n")
			fl.Flush()
		}
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3900,\"completion_tokens\":40}}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	r, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{Runs: 1, Gen: 40}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.From != "clock" || r.GenTokens != 40 || r.PromptTokens != 3900 || plain != 2 || calls != 4 {
		t.Fatalf("%+v calls=%d plain=%d", r, calls, plain)
	}
	if !strings.Contains(r.Text(), "timed by AFK") {
		t.Fatal(r.Text())
	}
}

func TestOpenAIServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"the request exceeds the available context size"}}`)
	}))
	defer srv.Close()
	_, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{}, nil)
	if err == nil || !strings.Contains(err.Error(), "exceeds the available context size") {
		t.Fatal(err)
	}
}

// A stream that ends without [DONE] or a finish_reason, or with an
// error event, is no result.
func TestOpenAICutOff(t *testing.T) {
	for name, tail := range map[string]string{
		"cut":   "",
		"error": "error: {\"code\":500,\"message\":\"child died\u001b[2J\"}\n\n",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for i := 0; i < 40; i++ {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"t\"}}]}\n\n")
			}
			fmt.Fprint(w, tail)
		}))
		_, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{Runs: 1}, nil)
		srv.Close()
		if err == nil || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("%s: %v", name, err)
		}
		if name == "error" && !strings.Contains(err.Error(), "child died") {
			t.Errorf("error event: %v", err)
		}
	}
}

func TestIdleGivesUp(t *testing.T) {
	old := Idle
	Idle = 100 * time.Millisecond
	defer func() { Idle = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"t\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	_, err := Run(context.Background(), srv.Client(), Target{Kind: OpenAI, Base: srv.URL, Model: "m"}, Options{}, nil)
	if err == nil || !strings.Contains(err.Error(), "sent nothing for") {
		t.Fatal(err)
	}
}

func TestCleanStatus(t *testing.T) {
	if got := Clean("500 \x1b[2Jevil\u2028" + strings.Repeat("é", 400)); strings.ContainsAny(got, "\x1b") || !strings.HasSuffix(got, "…") {
		t.Fatalf("%q", got)
	}
}
