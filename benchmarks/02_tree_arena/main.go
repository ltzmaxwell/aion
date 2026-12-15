package main

import (
	"fmt"
	"os"
)

type TreeNode struct {
	val   int64
	left  *TreeNode
	right *TreeNode
}

func makeTree(depth, seed int64) *TreeNode {
	if depth <= 0 {
		return &TreeNode{val: seed}
	}
	l := makeTree(depth-1, seed*3+1)
	r := makeTree(depth-1, seed*5+2)
	return &TreeNode{val: seed, left: l, right: r}
}

func checkTree(n *TreeNode) int64 {
	if n == nil {
		return 0
	}
	return n.val + (checkTree(n.left) - checkTree(n.right))
}

func main() {
	rounds := int64(300)
	depth := int64(11)
	if len(os.Args) >= 2 && os.Args[1] == "--smoke" {
		rounds = 15
		depth = 8
	}
	var acc int64
	for r := int64(0); r < rounds; r++ {
		root := makeTree(depth, r+1)
		acc += checkTree(root)
	}
	fmt.Printf("CHECKSUM=%d\n", acc)
}
