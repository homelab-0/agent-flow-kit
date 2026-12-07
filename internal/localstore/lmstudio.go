package localstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// LMStudio talks to LM Studio's own REST API (/api/v1, LM Studio 0.4
// and newer), which says what is loaded and loads and unloads models.
type LMStudio struct {
	Base   string // http://127.0.0.1:1234
	Client *http.Client
}

// LMStudioModel is one model LM Studio has downloaded.
type LMStudioModel struct {
	Key    string             `json:"key"`
	Type   string             `json:"type"` // llm, embedding, decision
	Loaded []LMStudioInstance `json:"loaded_instances"`
	MaxCtx int                `json:"max_context_length"`
}

// LMStudioInstance is one loaded copy of a model.
type LMStudioInstance struct {
	ID     string `json:"id"`
	Config struct {
		Ctx int `json:"context_length"`
	} `json:"config"`
}

// ErrLMStudioOld is returned when the server has no /api/v1.
var ErrLMStudioOld = errors.New("this LM Studio has no /api/v1 REST API (it came in LM Studio 0.4); update LM Studio")

func (l LMStudio) client() *http.Client {
	if l.Client != nil {
		return l.Client
	}
	return http.DefaultClient
}

func (l LMStudio) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(l.Base, "/")+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return l.client().Do(req)
}

func lmStudioErr(resp *http.Response, what string) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%s: LM Studio's server asks for an API key, which AFK doesn't have; turn off Require Authentication in LM Studio's server settings to bench there", what)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	var e struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && len(e.Error) > 0 {
		var s string
		if json.Unmarshal(e.Error, &s) == nil && s != "" {
			return fmt.Errorf("%s: LM Studio says: %s", what, s)
		}
		var o struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &o) == nil && o.Message != "" {
			return fmt.Errorf("%s: LM Studio says: %s", what, o.Message)
		}
	}
	return fmt.Errorf("%s: LM Studio answered %s", what, resp.Status)
}

// Models lists what LM Studio has downloaded, with what is loaded.
func (l LMStudio) Models(ctx context.Context) ([]LMStudioModel, error) {
	resp, err := l.do(ctx, http.MethodGet, "/api/v1/models", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// The list is always there from 0.4 on.
		return nil, fmt.Errorf("list LM Studio's models: %w", ErrLMStudioOld)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, lmStudioErr(resp, "list LM Studio's models")
	}
	var out struct {
		Models []LMStudioModel `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("list LM Studio's models: %w", err)
	}
	return out.Models, nil
}

// Find is LM Studio's model key, or false when it doesn't have it.
func (l LMStudio) Find(ctx context.Context, key string) (LMStudioModel, bool, error) {
	ms, err := l.Models(ctx)
	if err != nil {
		return LMStudioModel{}, false, err
	}
	for _, m := range ms {
		if m.Key == key {
			return m, true, nil
		}
	}
	return LMStudioModel{}, false, nil
}

// Load loads a new instance of model at ctxLen tokens (0: LM Studio's
// own choice) and returns its instance id.
func (l LMStudio) Load(ctx context.Context, model string, ctxLen int) (string, error) {
	body := map[string]any{"model": model}
	if ctxLen > 0 {
		body["context_length"] = ctxLen
	}
	resp, err := l.do(ctx, http.MethodPost, "/api/v1/models/load", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", lmStudioErr(resp, "load "+model)
	}
	var out struct {
		ID string `json:"instance_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.ID == "" {
		return "", fmt.Errorf("load %s: LM Studio's answer names no instance", model)
	}
	return out.ID, nil
}

// Unload unloads one loaded instance.
func (l LMStudio) Unload(ctx context.Context, instance string) error {
	resp, err := l.do(ctx, http.MethodPost, "/api/v1/models/unload", map[string]any{"instance_id": instance})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return lmStudioErr(resp, "unload "+instance)
	}
	return nil
}
