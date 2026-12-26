package llm

import (
	"context"
	"sync"
	"time"

	redis "github.com/redis/go-redis/v9"

	"atoman/internal/platform/redisx"
)

// Budget 记录全站当日已用 token。Add 返回累加后的当日总量，delta 可为负。
type Budget interface {
	Add(ctx context.Context, delta int64) (int64, error)
}

func dayKey(now time.Time) string {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	return redisx.Key("llm:tokens:" + now.In(loc).Format("20060102"))
}

// RedisBudget 用 Redis 计数；Redis 不可用时退回进程内计数。
type RedisBudget struct {
	client *redis.Client
	local  *MemoryBudget
	now    func() time.Time
}

func NewRedisBudget() *RedisBudget {
	return &RedisBudget{client: redisx.ClientFromEnv(), local: NewMemoryBudget(), now: time.Now}
}

func (b *RedisBudget) Add(ctx context.Context, delta int64) (int64, error) {
	if b.client == nil {
		return b.local.Add(ctx, delta)
	}
	key := dayKey(b.now())
	pipe := b.client.TxPipeline()
	incr := pipe.IncrBy(ctx, key, delta)
	pipe.Expire(ctx, key, 36*time.Hour)
	if _, err := pipe.Exec(ctx); err != nil {
		return b.local.Add(ctx, delta)
	}
	return incr.Val(), nil
}

// MemoryBudget 是进程内计数，用于测试和 Redis 不可用时。
type MemoryBudget struct {
	mu    sync.Mutex
	day   string
	total int64
	now   func() time.Time
}

func NewMemoryBudget() *MemoryBudget { return &MemoryBudget{now: time.Now} }

func (b *MemoryBudget) Add(_ context.Context, delta int64) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	day := dayKey(b.now())
	if day != b.day {
		b.day, b.total = day, 0
	}
	b.total += delta
	return b.total, nil
}
