package topology

import (
	"errors"
	"fmt"
)

// OrderChildren validates after_indices bounds, self-references, and acyclicity, returning a
// topological creation order where every dependency index appears before its dependents.
func OrderChildren(after [][]int) ([]int, error) {
	n := len(after)
	adj := make([][]int, n)
	inDeg := make([]int, n)
	for i, deps := range after {
		seen := make(map[int]bool, len(deps))
		for _, dep := range deps {
			if dep < 0 || dep >= n {
				return nil, fmt.Errorf("child %d: after_indices contains out-of-range index %d", i, dep)
			}
			if dep == i {
				return nil, fmt.Errorf("child %d: after_indices cannot reference itself", i)
			}
			if seen[dep] {
				continue
			}
			seen[dep] = true
			adj[dep] = append(adj[dep], i)
			inDeg[i]++
		}
	}
	queue := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if inDeg[i] == 0 {
			queue = append(queue, i)
		}
	}
	order := make([]int, 0, n)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		order = append(order, u)
		for _, v := range adj[u] {
			inDeg[v]--
			if inDeg[v] == 0 {
				queue = append(queue, v)
			}
		}
	}
	if len(order) != n {
		return nil, errors.New("after_indices contains a cycle")
	}
	return order, nil
}
