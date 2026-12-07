package localstore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Ollama talks to one Ollama server, which keeps its own models.
type Ollama struct {
	Base   string // http://127.0.0.1:11434
	Client *http.Client
}

func (o Ollama) post(ctx context.Context, path string, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.Base, "/")+path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return o.client().Do(req)
}

func (o Ollama) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return http.DefaultClient
}

func ollamaErr(resp *http.Response, what string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		return fmt.Errorf("%s: Ollama says: %s", what, e.Error)
	}
	return fmt.Errorf("%s: Ollama answered %s", what, resp.Status)
}

// Pull has Ollama download model, telling progress as layers arrive.
func (o Ollama) Pull(ctx context.Context, model string, progress Progress) error {
	resp, err := o.post(ctx, "/api/pull", map[string]any{"model": model, "stream": true})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ollamaErr(resp, "pull "+model)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var last string
	for sc.Scan() {
		var ev struct {
			Status    string `json:"status"`
			Digest    string `json:"digest"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
			Error     string `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return fmt.Errorf("pull %s: Ollama says: %s", model, ev.Error)
		}
		last = ev.Status
		if progress != nil && ev.Total > 0 {
			name := ev.Status
			if ev.Digest != "" {
				name = ev.Digest
				if len(name) > 19 {
					name = name[:19]
				}
			}
			progress(name, ev.Completed, ev.Total)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("pull %s: %v", model, err)
	}
	if last != "success" {
		return fmt.Errorf("pull %s ended without success (last: %q)", model, last)
	}
	return nil
}

// Loaded is a model Ollama holds in memory.
type Loaded struct {
	Name      string `json:"name"`
	Model     string `json:"model"`
	Size      int64  `json:"size"`
	SizeVRAM  int64  `json:"size_vram"`
	Context   int    `json:"context_length,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// PS lists the models Ollama has loaded.
func (o Ollama) PS(ctx context.Context) ([]Loaded, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(o.Base, "/")+"/api/ps", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ollamaErr(resp, "list loaded models")
	}
	var v struct {
		Models []Loaded `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&v); err != nil {
		return nil, err
	}
	return v.Models, nil
}

// Load has Ollama load model at ctxLen tokens of context (0: its
// default) without generating anything, and says how it was placed.
func (o Ollama) Load(ctx context.Context, model string, ctxLen int, keepAlive string) (Loaded, error) {
	body := map[string]any{"model": model, "prompt": "", "stream": false}
	if keepAlive != "" {
		body["keep_alive"] = keepAlive
	}
	if ctxLen > 0 {
		body["options"] = map[string]any{"num_ctx": ctxLen}
	}
	resp, err := o.post(ctx, "/api/generate", body)
	if err != nil {
		return Loaded{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Loaded{}, ollamaErr(resp, "load "+model)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	ps, err := o.PS(ctx)
	if err != nil {
		return Loaded{}, err
	}
	for _, l := range ps {
		if l.Name == model || l.Model == model || l.Name == model+":latest" {
			return l, nil
		}
	}
	return Loaded{}, fmt.Errorf("load %s: Ollama answered but doesn't list it as loaded", model)
}

// Unload asks Ollama to drop model from memory now (keep_alive 0).
func (o Ollama) Unload(ctx context.Context, model string) error {
	resp, err := o.post(ctx, "/api/generate", map[string]any{"model": model, "keep_alive": 0, "stream": false})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ollamaErr(resp, "unload "+model)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return nil
}

// Delete removes model from Ollama.
func (o Ollama) Delete(ctx context.Context, model string) error {
	b, _ := json.Marshal(map[string]string{"model": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, strings.TrimRight(o.Base, "/")+"/api/delete", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ollamaErr(resp, "delete "+model)
	}
	return nil
}
