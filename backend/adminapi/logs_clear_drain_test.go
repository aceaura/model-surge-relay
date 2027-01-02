package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/aceaura/model-surge-relay/backend/internal/testenv"
	"github.com/aceaura/model-surge-relay/backend/reqlog"
	"github.com/aceaura/model-surge-relay/backend/settings"
)

// 清空请求日志必须先把异步写入排空：writer 循环会把队列条目收进本地 batch，按
// flush 周期落库。若直接 TRUNCATE，这些尚未落库的日志会在清空之后被写回，用户
// 看到「清空后又冒出来」。同时排空不能靠丢弃——已入队的日志仍须写入后再清掉。
func TestClearLogsDrainsQueuedWriterBeforeTruncate(t *testing.T) {
	st := testenv.Store(t)
	_ = testenv.RedisRequired(t)
	service, err := settings.Load(context.Background(), settings.NewRepo(st.Pool()), settings.Settings{
		GatewayKey: "gateway-secret", CooldownThreshold: 3, CooldownDuration: time.Minute,
		ResponseHeaderTimeout: 2 * time.Second,
	}, "admin-secret")
	if err != nil {
		t.Fatal(err)
	}

	repo := reqlog.NewRepo(st.Pool())
	writer := reqlog.NewWriter(repo, nil, reqlog.WriterOptions{FlushInterval: 200 * time.Millisecond})
	runCtx, cancel := context.WithCancel(context.Background())
	go writer.Run(runCtx)
	t.Cleanup(func() {
		cancel()
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = writer.Close(closeCtx)
	})

	for i := 0; i < 3; i++ {
		if !writer.Enqueue(reqlog.RequestLog{
			RequestID: fmt.Sprintf("queued-%d", i), CreatedAt: time.Now().UTC(),
			Source: "gateway", Protocol: "openai_chat", Status: http.StatusOK,
		}) {
			t.Fatalf("enqueue %d failed", i)
		}
	}

	server := &Server{Store: st, AdminKey: "admin-secret", Settings: service, Logs: repo, LogWriter: writer}
	handler := server.Handler()
	// 立刻清空，赶在 200ms flush 周期之前。
	if resp := systemRequest(t, handler, http.MethodDelete, "/admin/logs/requests", nil, true); resp.Code != http.StatusNoContent {
		t.Fatalf("clear logs = %d %s", resp.Code, resp.Body.String())
	}
	// 等过若干个 flush 周期：未排空的话这些日志会在清空之后落库。
	time.Sleep(600 * time.Millisecond)

	resp := systemRequest(t, handler, http.MethodGet, "/admin/logs/requests", nil, true)
	if resp.Code != http.StatusOK {
		t.Fatalf("list logs = %d %s", resp.Code, resp.Body.String())
	}
	var body struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 0 {
		t.Fatalf("cleared logs came back after the async flush: %d entries", len(body.Items))
	}
	if stats := writer.Stats(); stats.Written != 3 {
		t.Fatalf("queued logs must be flushed, not dropped: written=%d dropped=%d", stats.Written, stats.Dropped)
	}
}
