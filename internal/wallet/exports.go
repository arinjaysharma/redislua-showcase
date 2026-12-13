package wallet

import "github.com/redis/go-redis/v9"

var (
	TransferScript *redis.Script = transferScript
	Source                       = scriptSrc
)
