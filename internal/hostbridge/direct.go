package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/pkg/pluginapi"
	"time"
)

type directHost struct {
	client  func() *bot.Client
	allowed map[string]bool
}

// Direct provides the capability-scoped host API without opening a listener.
func Direct(client func() *bot.Client, capabilities []string) (pluginapi.Host, error) {
	h := &directHost{client: client, allowed: map[string]bool{}}
	for _, c := range capabilities {
		if !methods[c] {
			return nil, errors.New("unknown host capability: " + c)
		}
		h.allowed[c] = true
	}
	return h, nil
}

var errSizeLimit = errors.New("size limit exceeded")

type limitCounter struct {
	n     int
	limit int
}

func (c *limitCounter) Write(p []byte) (int, error) {
	c.n += len(p)
	if c.n > c.limit {
		return 0, errSizeLimit
	}
	return len(p), nil
}

func jsonExceedsLimit(v any, limit int) (bool, error) {
	// json.Encoder appends a trailing '\n', so allow limit+1 bytes.
	c := &limitCounter{limit: limit + 1}
	err := json.NewEncoder(c).Encode(v)
	if errors.Is(err, errSizeLimit) {
		return true, nil
	}
	return false, err
}

func (h *directHost) Call(ctx context.Context, q pluginapi.Call) (pluginapi.Result, error) {
	if !h.allowed[q.Method] {
		return pluginapi.Result{}, errors.New("capability denied")
	}
	if len(q.Bytes) > 1<<20 || len(q.Text) > 1<<20 {
		return pluginapi.Result{}, errors.New("host request too large")
	}
	if tooBig, err := jsonExceedsLimit(q, 1<<20); err != nil {
		return pluginapi.Result{}, err
	} else if tooBig {
		return pluginapi.Result{}, errors.New("host request too large")
	}
	if err := ctx.Err(); err != nil {
		return pluginapi.Result{}, err
	}
	if h.client == nil {
		return pluginapi.Result{}, errDisconnected
	}
	b := h.client()
	if b == nil || b.Self() == nil {
		return pluginapi.Result{}, errDisconnected
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	result, err := dispatch(ctx, b, q)
	if err != nil {
		return result, err
	}
	if len(result.Bytes) > MaxMedia {
		return pluginapi.Result{}, errors.New("media exceeds 8 MiB")
	}
	if tooBig, err := jsonExceedsLimit(result, 12<<20); err != nil {
		return pluginapi.Result{}, err
	} else if tooBig {
		return pluginapi.Result{}, errors.New("response too large")
	}
	return result, nil
}
