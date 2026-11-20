// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"sort"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// unitOrder is the start order systemd keeps between a host's services:
// for each service, the services it starts before.
type unitOrder struct {
	next map[string][]string
	// read is set when the host's records hold the services' ordering
	// relations; records read before the kind kept them hold none.
	read bool
}

// readUnitOrder gathers the ordering relations of every service of a
// host, exported or not, since an order can pass through either kind.
func readUnitOrder(items []v1alpha1.ObjectItem) unitOrder {
	o := unitOrder{next: map[string][]string{}}
	add := func(first, then string) {
		first, then = strings.TrimSuffix(first, ".service"), strings.TrimSuffix(then, ".service")
		if first != then && !slices.Contains(o.next[first], then) {
			o.next[first] = append(o.next[first], then)
		}
	}
	for i := range items {
		it := &items[i]
		if it.Kind != "Service" {
			continue
		}
		after, okAfter := it.Status["after"].([]any)
		before, okBefore := it.Status["before"].([]any)
		o.read = o.read || okAfter || okBefore
		for _, x := range after {
			if s, ok := x.(string); ok {
				add(s, it.ID)
			}
		}
		for _, x := range before {
			if s, ok := x.(string); ok {
				add(it.ID, s)
			}
		}
	}
	return o
}

// reaches returns the services started after unit, directly or through
// others.
func (o unitOrder) reaches(unit string) map[string]bool {
	seen := map[string]bool{}
	todo := []string{strings.TrimSuffix(unit, ".service")}
	for len(todo) > 0 {
		u := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, v := range o.next[u] {
			if !seen[v] {
				seen[v] = true
				todo = append(todo, v)
			}
		}
	}
	return seen
}

// serviceRoleOrder sorts the roles of services as systemd orders their
// units, since one start of several units does not keep that order on
// every systemd release. Roles without recorded ordering, or ordered in
// a cycle, keep the order by name and are returned as byName.
func serviceRoleOrder(roles []string, plans []*hostExport) (ordered, byName []string) {
	roles = slices.Sorted(slices.Values(roles))
	index := map[string]int{}
	for i, r := range roles {
		index[r] = i
	}
	after := make([]map[int]bool, len(roles))
	for i := range after {
		after[i] = map[int]bool{}
	}
	noData := map[string]bool{}
	for _, h := range plans {
		units := map[string]int{}
		for _, r := range roles {
			if rh := h.roles[r]; rh != nil && rh.service != nil {
				units[strings.TrimSuffix(rh.service.Unit, ".service")] = index[r]
			}
		}
		if !h.order.read {
			for u := range units {
				noData[roles[units[u]]] = true
			}
			continue
		}
		for u, i := range units {
			for v := range h.order.reaches(u) {
				if j, ok := units[v]; ok && j != i {
					after[j][i] = true
				}
			}
		}
	}

	// A cycle is a strongly connected component of several roles.
	comp := components(len(roles), after)
	size := map[int]int{}
	for _, c := range comp {
		size[c]++
	}
	for i, r := range roles {
		if size[comp[i]] > 1 || noData[r] {
			byName = append(byName, r)
		}
	}

	// Components in dependency order, the lowest role name first.
	waits := map[int]map[int]bool{}
	for i := range roles {
		for j := range after[i] {
			if comp[i] != comp[j] {
				if waits[comp[i]] == nil {
					waits[comp[i]] = map[int]bool{}
				}
				waits[comp[i]][comp[j]] = true
			}
		}
	}
	members := map[int][]int{}
	for i := range roles {
		members[comp[i]] = append(members[comp[i]], i)
	}
	done := map[int]bool{}
	for len(done) < len(members) {
		best := -1
		for c, m := range members {
			if done[c] {
				continue
			}
			free := true
			for w := range waits[c] {
				if !done[w] {
					free = false
					break
				}
			}
			if free && (best == -1 || m[0] < members[best][0]) {
				best = c
			}
		}
		done[best] = true
		for _, i := range members[best] {
			ordered = append(ordered, roles[i])
		}
	}
	return ordered, byName
}

// components returns the strongly connected component of each node of
// a graph whose edges go from a node to those in its set.
func components(n int, edges []map[int]bool) []int {
	comp := make([]int, n)
	low := make([]int, n)
	num := make([]int, n)
	onStack := make([]bool, n)
	var stack []int
	next, count := 1, 0
	var visit func(v int)
	visit = func(v int) {
		num[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		targets := make([]int, 0, len(edges[v]))
		for w := range edges[v] {
			targets = append(targets, w)
		}
		sort.Ints(targets)
		for _, w := range targets {
			if num[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], num[w])
			}
		}
		if low[v] == num[v] {
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = count
				if w == v {
					break
				}
			}
			count++
		}
	}
	for v := range n {
		if num[v] == 0 {
			visit(v)
		}
	}
	return comp
}
