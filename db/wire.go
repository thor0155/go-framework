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
	NewMongoConfig,
	NewMongoDB,
	ProvideObjects,
)

func ProvideObjects(mysqlDB MysqlDB, mongoDB MongoDB, redisDB RedisDB) Objects {
	return Objects{mysqlDB, mongoDB, redisDB}
}
