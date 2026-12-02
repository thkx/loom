// Package budget 原样迁移 agentflow internal/llm.Budget：层级预算（agent → job → daily），
// Limit<=0 表示只统计不限额。在 Loom 里通过 model.before/model.after Hook 接入（文档第 3.3 节），
// 而不是写死在 Agent Loop 里。
package budget

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrExceeded = errors.New("budget exceeded")

type Budget struct {
	Name   string
	Limit  float64
	Parent *Budget
	Daily  *time.Location

	mu       sync.Mutex
	spent    float64
	reserved float64
	day      string
}

func New(name string, limit float64, parent *Budget) *Budget {
	return &Budget{Name: name, Limit: limit, Parent: parent}
}

func (b *Budget) rollover() {
	if b.Daily == nil {
		return
	}
	today := time.Now().In(b.Daily).Format("2006-01-02")
	if today != b.day {
		b.day, b.spent = today, 0
	}
}

func (b *Budget) Reserve(amount float64) (func(actual float64), error) {
	var locked []*Budget
	for cur := b; cur != nil; cur = cur.Parent {
		cur.mu.Lock()
		cur.rollover()
		if cur.Limit > 0 && cur.spent+cur.reserved+amount > cur.Limit {
			left := cur.Limit - cur.spent - cur.reserved
			cur.mu.Unlock()
			for _, l := range locked {
				l.mu.Lock()
				l.reserved -= amount
				l.mu.Unlock()
			}
			return nil, fmt.Errorf("%w: %s 剩余 $%.4f，本次预计 $%.4f", ErrExceeded, cur.Name, left, amount)
		}
		cur.reserved += amount
		cur.mu.Unlock()
		locked = append(locked, cur)
	}
	var once sync.Once
	return func(actual float64) {
		once.Do(func() {
			for _, l := range locked {
				l.mu.Lock()
				l.reserved -= amount
				l.spent += actual
				l.mu.Unlock()
			}
		})
	}, nil
}

func (b *Budget) Ratio() float64 {
	max := 0.0
	for cur := b; cur != nil; cur = cur.Parent {
		cur.mu.Lock()
		cur.rollover()
		if cur.Limit > 0 {
			if r := (cur.spent + cur.reserved) / cur.Limit; r > max {
				max = r
			}
		}
		cur.mu.Unlock()
	}
	return max
}

func (b *Budget) Spent() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollover()
	return b.spent
}

func (b *Budget) SetLimit(v float64) {
	b.mu.Lock()
	b.Limit = v
	b.mu.Unlock()
}
