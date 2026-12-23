package webdav

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/OrionG-hub/laowangbot/internal/bot"
	"github.com/OrionG-hub/laowangbot/internal/command"
)

const progressInterval = 1500 * time.Millisecond

func renderProgressBar(done, total int64) (string, float64) {
	if total <= 0 {
		return "", 0
	}
	pct := float64(done) * 100 / float64(total)
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	const slots = 10
	filled := int(pct/10 + 0.5)
	if filled > slots {
		filled = slots
	}
	return "[" + strings.Repeat("▓", filled) + strings.Repeat("░", slots-filled) + "]", pct
}

type progressReporter struct {
	edit            func(context.Context, string) error
	now             func() time.Time
	interval        time.Duration
	mu              sync.Mutex
	lastEdit        time.Time
	backoffUntil    time.Time
	lastText        string
	lastSampleTime  time.Time
	lastSampleBytes int64
	smoothRate      float64
}

func newProgressReporter(edit func(context.Context, string) error, now func() time.Time) *progressReporter {
	if now == nil {
		now = time.Now
	}
	return &progressReporter{
		edit:     edit,
		now:      now,
		interval: progressInterval,
	}
}

func (p *progressReporter) rate(now time.Time, done int64) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lastSampleTime.IsZero() {
		p.lastSampleTime = now
		p.lastSampleBytes = done
		return 0
	}
	dt := now.Sub(p.lastSampleTime).Seconds()
	if dt <= 0 {
		return p.smoothRate
	}
	inst := float64(max(0, done-p.lastSampleBytes)) / dt
	if p.smoothRate <= 0 {
		p.smoothRate = inst
	} else {
		p.smoothRate = 0.6*inst + 0.4*p.smoothRate
	}
	p.lastSampleTime = now
	p.lastSampleBytes = done
	return p.smoothRate
}

func (p *progressReporter) resetRate(done int64) {
	p.mu.Lock()
	p.lastSampleTime = p.now()
	p.lastSampleBytes = done
	p.smoothRate = 0
	p.mu.Unlock()
}

func (p *progressReporter) report(ctx context.Context, text string, force bool) {
	if p.edit == nil {
		return
	}
	now := p.now()
	p.mu.Lock()
	if text == p.lastText {
		p.mu.Unlock()
		return
	}
	if !force {
		if now.Before(p.backoffUntil) {
			p.mu.Unlock()
			return
		}
		if !p.lastEdit.IsZero() && now.Sub(p.lastEdit) < p.interval {
			p.mu.Unlock()
			return
		}
	}
	p.lastEdit = now
	p.lastText = text
	p.mu.Unlock()

	editCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	err := p.edit(editCtx, text)
	cancel()
	if err != nil {
		if wait, ok := bot.FloodWait(err); ok {
			p.mu.Lock()
			p.backoffUntil = p.now().Add(wait + 500*time.Millisecond)
			p.mu.Unlock()
		}
	}
}

func formatTransfer(prefix, icon, verb, filename string, done, total int64, rate float64, extra string) string {
	rateSuffix := ""
	if rate > 0 {
		rateSuffix = fmt.Sprintf(" · %.2f MiB/s", rate/(1<<20))
	}
	if total > 0 {
		bar, pct := renderProgressBar(done, total)
		shownDone := min(done, total)
		return fmt.Sprintf("%s%s %s · %s\n%s %.0f%% · %.1f / %.1f MiB%s%s",
			prefix, icon, verb, command.Code(truncate(filename, 48)),
			bar, pct, float64(shownDone)/(1<<20), float64(total)/(1<<20), rateSuffix, extra)
	}
	return fmt.Sprintf("%s%s %s · %s\n已处理 %.1f MiB%s%s",
		prefix, icon, verb, command.Code(truncate(filename, 48)),
		float64(done)/(1<<20), rateSuffix, extra)
}
