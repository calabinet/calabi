//go:build !ios

package mesh

var sockBufLadder = []int{7 << 20, 4 << 20, 2 << 20, 1 << 20, 512 << 10, 256 << 10}
