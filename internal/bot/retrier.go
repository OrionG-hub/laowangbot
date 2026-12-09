package bot

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// Retrier 是连接中间件，补上 MiBox 所用的 teleproto 对每个请求都做、gotd 不做的两种重试：
//
//   - FLOOD_WAIT：要求等的时间不超过 MaxWait 时等够再重试（teleproto 的 floodSleepThreshold，默认 60 秒）。
//   - Telegram 服务端内部错误（5xx、RPC_CALL_FAIL、RPC_MCGET_FAIL）：等 2 秒重试。
//
// 两种都最多重试 Attempts 次（teleproto 的 requestRetries，默认 5），之后把错误交给调用方。
// 这两种错误都表示请求没被执行，重试不会重复操作。从 MiBox 移植来的命令都默认有这层
// 保护，以前没有时，几秒的限流就会让整条命令失败。
//
// updates.getChannelDifference 例外，见 selfRecovering。
type Retrier struct {
	Logger   *slog.Logger
	MaxWait  time.Duration
	Attempts int
	// sleep 默认是按 ctx 可取消地等待，测试里换掉。
	sleep func(ctx context.Context, d time.Duration) error
}

// serverFailure 是 teleproto 等 2 秒重试的那类错误。
func serverFailure(err error) bool {
	rpcErr, ok := tgerr.As(err)
	return ok && (rpcErr.Code >= 500 || rpcErr.IsOneOf("RPC_CALL_FAIL", "RPC_MCGET_FAIL"))
}

// selfRecovering 判断请求是不是 gotd 更新引擎自己会补救的那种，这种请求原样交出失败，不重试。
//
// 更新引擎给每个群组开一个协程补抓漏掉的更新（updates.getChannelDifference），失败了它会
// 在下一次发现缺口或空闲轮询时再补，不需要这里重试；而这里一重试，那个协程就被卡住：
// 服务端错误要等 5 次 × 2 秒，限流更是每次等几秒到一分钟。协程卡住时它那个群组只有
// 10 格缓冲，塞满后会挡住所有对话的更新，收藏夹里的命令也跟着没反应。2026-09-27
// Telegram 连续十个小时对部分群组回 PERSISTENT_TIMESTAMP_OUTDATED，那天记了 1230 次这样的重试，
// 整个账号时不时卡住。
func selfRecovering(input bin.Encoder) bool {
	switch input.(type) {
	case *tg.UpdatesGetChannelDifferenceRequest, *tg.UpdatesGetDifferenceRequest:
		return true
	default:
		return false
	}
}

// Handle 实现 telegram.Middleware。
func (f Retrier) Handle(next tg.Invoker) telegram.InvokeFunc {
	sleep := f.sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	return func(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
		if selfRecovering(input) {
			return next.Invoke(ctx, input, output)
		}
		for attempt := 1; ; attempt++ {
			err := next.Invoke(ctx, input, output)
			if err == nil || attempt > f.Attempts {
				return err
			}
			var wait time.Duration
			if flood, flooded := tgerr.AsFloodWait(err); flooded {
				if flood > f.MaxWait {
					return err
				}
				// 多等一秒：Telegram 给的秒数是取整后的，掐着点重试常常又被限。
				wait = flood + time.Second
				f.log("rpc.flood_wait", input, flood, attempt)
			} else if serverFailure(err) {
				backoff := time.Second << min(attempt-1, 3)
				jitter := time.Duration(rand.IntN(500)) * time.Millisecond
				wait = backoff + jitter
				f.log("rpc.server_error", input, wait, attempt)
			} else {
				return err
			}
			if deadline, ok := ctx.Deadline(); ok && time.Now().Add(wait).After(deadline) {
				return err
			}
			if sleepErr := sleep(ctx, wait); sleepErr != nil {
				return sleepErr
			}
		}
	}
}

func (f Retrier) log(event string, input bin.Encoder, wait time.Duration, attempt int) {
	if f.Logger != nil {
		f.Logger.Info(event, slog.String("method", methodName(input)), slog.Duration("wait", wait), slog.Int("attempt", attempt))
	}
}

// methodName 是请求的 TL 名称，如 channels.getMessages，只用于日志。
func methodName(input bin.Encoder) string {
	if named, ok := input.(interface{ TypeName() string }); ok {
		return named.TypeName()
	}
	return "unknown"
}
