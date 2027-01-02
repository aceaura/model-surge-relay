package reqlog

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

const (
	DefaultQueueCapacity    = 4096
	DefaultBatchSize        = 500
	DefaultFlushInterval    = time.Second
	DefaultDropWarnInterval = time.Minute
)

// flushTimeout 是运行态单次写库的上限，与取消退出路径同一口径。PG 黑洞（连接已
// 建立、查询发出去却永不回应，部署 DSN 未设 statement_timeout）时循环最多被占住
// 这么久，之后放弃该批并计入 FailedBatches，继续消费队列。
const flushTimeout = 5 * time.Second

// Sink is the non-blocking logging dependency used by the gateway.
type Sink interface {
	Enqueue(RequestLog) bool
}

type WriterOptions struct {
	QueueCapacity    int
	BatchSize        int
	FlushInterval    time.Duration
	DropWarnInterval time.Duration
	Now              func() time.Time
}

type WriterStats struct {
	Queued        int    `json:"queued"`
	Written       uint64 `json:"written"`
	Dropped       uint64 `json:"dropped"`
	FailedBatches uint64 `json:"failed_batches"`
}

type batchRepository interface {
	writeBatch(context.Context, []RequestLog) error
}

type Writer struct {
	repo   batchRepository
	logger *slog.Logger
	opts   WriterOptions
	ch     chan RequestLog

	mu       sync.Mutex
	closed   bool
	closeCtx context.Context
	cancel   context.CancelFunc
	stop     chan struct{}
	done     chan struct{}
	drain    chan chan struct{}
	start    sync.Once
	close    sync.Once

	running       atomic.Bool
	written       atomic.Uint64
	dropped       atomic.Uint64
	failedBatches atomic.Uint64
	lastDropWarn  atomic.Int64
	hasDropWarn   atomic.Bool
}

func NewWriter(repo *Repo, logger *slog.Logger, opts WriterOptions) *Writer {
	return newWriter(repo, logger, opts)
}

func newWriter(repo batchRepository, logger *slog.Logger, opts WriterOptions) *Writer {
	if opts.QueueCapacity <= 0 {
		opts.QueueCapacity = DefaultQueueCapacity
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = DefaultFlushInterval
	}
	if opts.DropWarnInterval <= 0 {
		opts.DropWarnInterval = DefaultDropWarnInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Writer{
		repo: repo, logger: logger, opts: opts, ch: make(chan RequestLog, opts.QueueCapacity),
		stop: make(chan struct{}), done: make(chan struct{}), drain: make(chan chan struct{}),
	}
}

// Enqueue never waits for the worker or the database.
func (w *Writer) Enqueue(log RequestLog) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	select {
	case w.ch <- log:
		return true
	default:
		dropped := w.dropped.Add(1)
		w.warnDropped(dropped)
		return false
	}
}

func (w *Writer) warnDropped(dropped uint64) {
	now := w.opts.Now().UnixNano()
	interval := w.opts.DropWarnInterval.Nanoseconds()
	previous := w.lastDropWarn.Load()
	if w.hasDropWarn.Load() && now-previous < interval {
		return
	}
	if w.lastDropWarn.CompareAndSwap(previous, now) {
		w.hasDropWarn.Store(true)
		w.logger.Warn("request log queue full; dropping new logs", "component", "misc", "dropped", dropped)
	}
}

// Run owns batching until Close or context cancellation. Only one run loop is
// started; subsequent Run calls wait for that loop to finish.
func (w *Writer) Run(ctx context.Context) {
	started := false
	w.start.Do(func() {
		started = true
		defer close(w.done)
		w.loop(ctx)
	})
	if !started {
		<-w.done
	}
}

func (w *Writer) loop(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.running.Store(true)
	defer w.running.Store(false)
	w.mu.Lock()
	w.cancel = cancel
	w.mu.Unlock()
	ticker := time.NewTicker(w.opts.FlushInterval)
	defer ticker.Stop()
	batch := make([]RequestLog, 0, w.opts.BatchSize)
	flush := func(flushCtx context.Context) {
		if len(batch) == 0 {
			return
		}
		w.flush(flushCtx, batch)
		batch = batch[:0]
	}
	// closingContext 报告是否已进入关闭流程并给出 Close 提供的上下文。
	closingContext := func() (context.Context, bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.closed && w.closeCtx != nil {
			return w.closeCtx, true
		}
		return nil, false
	}
	// flushNow 落库当前 batch。运行态每次写库都带 flushTimeout 上限：无期限的
	// runCtx 会让 PG 黑洞时的 CopyFrom 永久占住单线程循环，队列填满后所有后续日志
	// 被丢弃，Drain 与清空日志也一起挂死。关闭路径仍完全尊重调用方 ctx。
	flushNow := func() {
		if closeCtx, closing := closingContext(); closing {
			flush(closeCtx)
			return
		}
		fctx, cancel := context.WithTimeout(runCtx, flushTimeout)
		defer cancel()
		flush(fctx)
	}
	// drainQueued 把队列里已有的条目全部收进 batch 并落库。只在循环内调用：batch
	// 是循环私有的，外部 goroutine 直接读 w.ch 会漏掉已经收进 batch 的那部分。
	drainQueued := func(flushFn func()) {
		for {
			select {
			case log := <-w.ch:
				batch = append(batch, log)
				if len(batch) >= w.opts.BatchSize {
					flushFn()
				}
			default:
				flushFn()
				return
			}
		}
	}
	for {
		select {
		case log := <-w.ch:
			batch = append(batch, log)
			if len(batch) >= w.opts.BatchSize {
				flushNow()
			}
		case <-ticker.C:
			flushNow()
		case ack := <-w.drain:
			flushNow()
			drainQueued(flushNow)
			close(ack)
		case <-w.stop:
			w.mu.Lock()
			closeCtx := w.closeCtx
			w.mu.Unlock()
			if closeCtx == nil {
				closeCtx = context.Background()
			}
			drainQueued(func() { flush(closeCtx) })
			return
		case <-runCtx.Done():
			// Flush local batch and currently queued entries with a fresh bounded
			// context (never the canceled runCtx) so cancellation never silently
			// discards items already pulled out of w.ch.
			fctx, fcancel := context.WithTimeout(context.Background(), flushTimeout)
			drainQueued(func() { flush(fctx) })
			fcancel()
			return
		}
	}
}

// Drain 让运行中的循环立刻写出本地 batch 与队列里的条目，返回时它们已落库（写库
// 失败则计入 Stats().FailedBatches，与周期 flush 同一口径）。清空请求日志前必须
// 调用：否则 TRUNCATE 之后这些尚未落库的日志还会被写回，用户看到「清空后又冒出来」。
// 循环未运行或已退出时退化为直接排空队列。ctx 只约束等待，不中断已开始的写库；
// 写库自身另有 flushTimeout 上限，PG 黑洞时不会把调用方一起挂死。
func (w *Writer) Drain(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !w.running.Load() {
		w.flushRemaining(ctx)
		return ctx.Err()
	}
	ack := make(chan struct{})
	select {
	case w.drain <- ack:
	case <-w.done:
		// 循环刚好退出：它自身已排空，这里只兜底捡残留。
		w.flushRemaining(ctx)
		return ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-ack:
		return nil
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Writer) flush(ctx context.Context, batch []RequestLog) {
	if len(batch) == 0 {
		return
	}
	if w.repo == nil {
		w.failedBatches.Add(1)
		w.logger.Warn("request log batch failed", "component", "misc", "error", "repository is nil", "requests", len(batch))
		return
	}
	if err := w.repo.writeBatch(ctx, batch); err != nil {
		w.failedBatches.Add(1)
		w.logger.Warn("request log batch failed", "component", "misc", "error", err, "requests", len(batch))
		return
	}
	w.written.Add(uint64(len(batch)))
}

// Close rejects new entries, flushes queued entries, and honors ctx while
// waiting for an in-flight CopyFrom. It is safe to call more than once.
func (w *Writer) Close(ctx context.Context) error {
	w.close.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.closeCtx = ctx
		w.mu.Unlock()
		close(w.stop)
		go func() {
			select {
			case <-ctx.Done():
				w.mu.Lock()
				cancel := w.cancel
				w.mu.Unlock()
				if cancel != nil {
					cancel()
				}
			case <-w.done:
			}
		}()
	})
	w.start.Do(func() {
		go func() {
			defer close(w.done)
			w.loop(context.Background())
		}()
	})
	select {
	case <-w.done:
		// If Run previously exited by cancellation, Close still drains anything
		// left behind. Normally the run loop has already emptied the channel.
		w.flushRemaining(ctx)
		if err := ctx.Err(); err != nil {
			w.logger.Warn("request log close timed out", "component", "misc", "queued", len(w.ch))
			return err
		}
		return nil
	case <-ctx.Done():
		w.logger.Warn("request log close timed out", "component", "misc", "queued", len(w.ch))
		return ctx.Err()
	}
}

func (w *Writer) flushRemaining(ctx context.Context) {
	batch := make([]RequestLog, 0, w.opts.BatchSize)
	flush := func() bool {
		if len(batch) == 0 {
			return true
		}
		if err := ctx.Err(); err != nil {
			for _, log := range batch {
				select {
				case w.ch <- log:
				default:
					w.dropped.Add(1)
				}
			}
			batch = batch[:0]
			return false
		}
		w.flush(ctx, batch)
		batch = batch[:0]
		return true
	}
	for {
		select {
		case log := <-w.ch:
			batch = append(batch, log)
			if len(batch) >= w.opts.BatchSize && !flush() {
				return
			}
		default:
			_ = flush()
			return
		}
	}
}

func (w *Writer) Stats() WriterStats {
	return WriterStats{
		Queued: len(w.ch), Written: w.written.Load(), Dropped: w.dropped.Load(),
		FailedBatches: w.failedBatches.Load(),
	}
}
