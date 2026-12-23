package db

import (
	"github.com/google/wire"
	"github.com/thor0155/go-framework/obj"
)

type Objects obj.Objects

var ProvideSet = wire.NewSet(
	NewRedisConfig,
	NewRedisDB,
	NewMysqlConfig,
	NewMysqlDB,
	ProvideObjects,
)

// ProvideObjects is MySQL and Redis; MongoDB is package db/mongodb's.
func ProvideObjects(mysqlDB MysqlDB, redisDB RedisDB) Objects {
	return Objects{mysqlDB, redisDB}
}
