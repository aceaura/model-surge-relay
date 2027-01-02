//go:build !race

package selection

import "testing"

// 分配计数断言只在非 race 构建下运行。testing.AllocsPerRun 量的是进程级 Mallocs
// 差值，而 -race 插桩自身会分配（影子内存、同步对象），于是同一份算法在 Σweight 40
// 与 400000 之间会凭空多出 4–7 个分配，稳定超出 +2 容差：实测容器内 -race 连跑 5
// 次挂 4 次（explain=true 尤甚），非 race 连跑 20 次全过。也就是说 race 构建里这条
// 断言量到的是插桩噪声而非算法退化，会把无关改动误判成红。
//
// 紧容差仍由每轮非 race 全量回归把关；真正要防的退化（按 Σweight 物化权重序列）
// 会多出与 400000 同量级的分配，不可能被漏掉。
func TestWeightedRoundRobinAllocationsDoNotScaleWithTotalWeight(t *testing.T) {
	// Same member count, wildly different Σweight: allocation count must stay
	// flat, otherwise every request pays for the expanded weight sequence.
	measure := func(weight int, explain bool) float64 {
		candidates := wrrCanonicalCandidates(make([]int, 40))
		for index := range candidates {
			candidates[index].Weight = weight
		}
		options := Options{Explain: explain}
		// Offset 7 normalizes to slot 7 for both totals, so the explanation
		// strings keep identical length and cannot skew the allocation count.
		return testing.AllocsPerRun(5, func() {
			if _, err := Select(OrderWeightedRoundRobin, candidates, RequestFacts{}, options, 7, 7); err != nil {
				t.Fatalf("weight %d: %v", weight, err)
			}
		})
	}

	for _, explain := range []bool{false, true} {
		small := measure(1, explain)     // Σweight = 40
		large := measure(10000, explain) // Σweight = 400000
		if large > small+2 {
			t.Fatalf("explain=%t: allocations grew from %.1f to %.1f when Σweight went 40 → 400000; "+
				"the weight sequence must not be materialized per request", explain, small, large)
		}
	}
}
