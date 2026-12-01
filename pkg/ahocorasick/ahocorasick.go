// Package ahocorasick 提供 Aho-Corasick 多模式串匹配实现。
package ahocorasick

import "strings"

type node struct {
	children map[byte]*node
	fail     *node
	word     string
}

// Matcher 是只读的 Aho-Corasick 自动机，可并发调用 Find。
type Matcher struct {
	root *node
}

// New 根据词条列表构建大小写不敏感的多模式自动机。
func New(words []string) *Matcher {
	root := &node{children: make(map[byte]*node)}

	for _, w := range words {
		if w == "" {
			continue
		}
		lowered := strings.ToLower(w)
		cur := root
		for i := 0; i < len(lowered); i++ {
			c := lowered[i]
			next, ok := cur.children[c]
			if !ok {
				next = &node{children: make(map[byte]*node)}
				cur.children[c] = next
			}
			cur = next
		}
		if cur.word == "" {
			cur.word = w
		}
	}

	queue := make([]*node, 0, 16)
	for _, child := range root.children {
		child.fail = root
		queue = append(queue, child)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for c, child := range cur.children {
			f := cur.fail
			for f != nil {
				if next, ok := f.children[c]; ok {
					child.fail = next
					break
				}
				f = f.fail
			}
			if child.fail == nil {
				child.fail = root
			}
			queue = append(queue, child)
		}
	}

	return &Matcher{root: root}
}

// Find 返回文本中起点最早的命中词条，同起点时返回较长词条。
func (m *Matcher) Find(text string) (string, bool) {
	if m == nil || m.root == nil || len(m.root.children) == 0 {
		return "", false
	}

	text = strings.ToLower(text)
	cur := m.root
	bestWord := ""
	bestStart := -1
	for i := 0; i < len(text); i++ {
		c := text[i]
		for cur != m.root {
			if _, ok := cur.children[c]; ok {
				break
			}
			cur = cur.fail
		}
		if next, ok := cur.children[c]; ok {
			cur = next
		}
		// 扫描完整文本以保证长词条在后文结束时仍能按最早起点胜出。
		for n := cur; n != nil; n = n.fail {
			if n.word != "" {
				start := i - len(n.word) + 1
				if bestStart < 0 || start <= bestStart {
					bestStart = start
					bestWord = n.word
				}
				break
			}
		}
	}
	return bestWord, bestStart >= 0
}
