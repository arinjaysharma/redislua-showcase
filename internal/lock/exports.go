package lock

import "github.com/redis/go-redis/v9"

var (
	UnlockScript *redis.Script = unlockScript
	Source                     = scriptSrc
)
