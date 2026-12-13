package flashsale

import "github.com/redis/go-redis/v9"

var (
	BuyScript *redis.Script = script
	Source                  = scriptSrc
)
