//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("The protected viewer needs Windows: other systems do not let an app keep its window out of screenshots reliably.")
}
