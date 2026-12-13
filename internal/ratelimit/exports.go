package ratelimit

import "github.com/redis/go-redis/v9"

// Exported so the race demos and the script viewer use the exact same Lua.
var (
	SlidingWindowScript *redis.Script = script
	SlidingWindowSource               = scriptSrc
	TokenBucketSource                 = tokenBucketSrc
)
