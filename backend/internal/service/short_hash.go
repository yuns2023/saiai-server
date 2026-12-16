package service

import (
	"strconv"

	"github.com/cespare/xxhash/v2"
)

// shortHash 使用 XXHash64 + Base36 生成短 hash（最长 13 字符，长度可变）
// XXHash64 比 SHA256 快约 10 倍，Base36 比 Hex 短约 20%
func shortHash(data []byte) string {
	h := xxhash.Sum64(data)
	return strconv.FormatUint(h, 36)
}
