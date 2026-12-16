package httpadmin

import (
	"sync"
	"time"

	"pagehub/internal/auth"
)

// oneTime holds a secret (initial password, new token) between a POST and
// the GET it redirects to, bound to the session that created it and read at
// most once (Codex M3: POST/303/GET without putting secrets in URLs).
type oneTime struct {
	mu sync.Mutex
	m  map[string]oneTimeItem
}

type oneTimeItem struct {
	v   any
	exp time.Time
}

const oneTimeTTL = 5 * time.Minute

func oneTimeKey(sessionToken, kind string) string { return auth.Hash(sessionToken) + ":" + kind }

func (o *oneTime) put(sessionToken, kind string, v any, now time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = map[string]oneTimeItem{}
	}
	for k, it := range o.m {
		if now.After(it.exp) {
			delete(o.m, k)
		}
	}
	o.m[oneTimeKey(sessionToken, kind)] = oneTimeItem{v: v, exp: now.Add(oneTimeTTL)}
}

func (o *oneTime) take(sessionToken, kind string, now time.Time) any {
	o.mu.Lock()
	defer o.mu.Unlock()
	k := oneTimeKey(sessionToken, kind)
	it, ok := o.m[k]
	if !ok {
		return nil
	}
	delete(o.m, k)
	if now.After(it.exp) {
		return nil
	}
	return it.v
}
