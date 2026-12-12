package httpx

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/thor0155/go-framework/errorx"
)

// PathUint64 parses the path parameter name as an unsigned integer ID, or
// returns an InvalidRequest error naming the parameter.
func PathUint64(c *gin.Context, name string) (uint64, error) {
	id, err := strconv.ParseUint(c.Param(name), 10, 64)
	if err != nil {
		return 0, errorx.Errorf(errorx.ErrorCodeInvalidRequest, "invalid "+name)
	}
	return id, nil
}
