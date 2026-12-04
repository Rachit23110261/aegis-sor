package agents

import (
	"math/rand"
	"runtime"
	"sync"
)

// BrokerShard owns a deterministic partition of brokers and reuses a pre-allocated intent buffer.
type BrokerShard struct {
	id      int
	brokers []*Broker
	order   []int
	rng     *rand.Rand
	intents []OrderIntent
}

// ShardPool distributes tick evaluation across N = runtime.NumCPU() worker goroutines.
type ShardPool struct {
	shards []*BrokerShard
}

// NewShardPool partitions the population's brokers across numShards workers (defaults to NumCPU).
func NewShardPool(pop *Population, seed uint64, numShards int) *ShardPool {
	if numShards <= 0 {
		numShards = runtime.NumCPU()
	}
	if numShards > len(pop.Brokers) && len(pop.Brokers) > 0 {
		numShards = len(pop.Brokers)
	}

	shards := make([]*BrokerShard, numShards)
	for s := 0; s < numShards; s++ {
		shards[s] = &BrokerShard{
			id:      s,
			rng:     rand.New(rand.NewSource(int64(seed) + int64(s)*7919)),
			intents: make([]OrderIntent, 0, 256),
		}
	}

	for _, b := range pop.Brokers {
		s := int(b.ID) % numShards
		shards[s].brokers = append(shards[s].brokers, b)
	}

	for _, sh := range shards {
		sh.order = make([]int, len(sh.brokers))
		for i := range sh.order {
			sh.order[i] = i
		}
	}

	return &ShardPool{shards: shards}
}

// EvaluateTick runs all shards concurrently on an immutable MarketSnapshot and invokes emit
// sequentially on the caller goroutine to preserve deterministic order sequencing.
func (sp *ShardPool) EvaluateTick(snap MarketSnapshot, emit func(b *Broker, intent OrderIntent)) {
	var wg sync.WaitGroup
	wg.Add(len(sp.shards))
	for _, sh := range sp.shards {
		go func(shard *BrokerShard) {
			defer wg.Done()
			shard.intents = shard.intents[:0]

			shard.rng.Shuffle(len(shard.order), func(i, j int) {
				shard.order[i], shard.order[j] = shard.order[j], shard.order[i]
			})

			for _, idx := range shard.order {
				b := shard.brokers[idx]
				generated := b.Strategy.OnTick(b, snap)
				for _, intent := range generated {
					intent.BrokerID = b.ID
					shard.intents = append(shard.intents, intent)
				}
			}
		}(sh)
	}

	wg.Wait()

	// Dispatch collected intents into SOR / UDPGateway
	for _, sh := range sp.shards {
		for _, intent := range sh.intents {
			// Find broker pointer via local shard slice
			for _, b := range sh.brokers {
				if b.ID == intent.BrokerID {
					emit(b, intent)
					break
				}
			}
		}
	}
}
