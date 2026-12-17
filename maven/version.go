package maven

import (
	"fmt"
	"strings"
)

// Maven's version ordering (ComparableVersion): numbers and qualifiers
// split on "." and "-" and on digit/letter changes; trailing zeros and
// release qualifiers don't count (1.0 = 1 = 1-ga); qualifiers order
// alpha < beta < milestone < rc = cr < snapshot < "" (release) < sp, then
// unknown ones alphabetically.

type vitem interface {
	cmp(other vitem) int // other may be nil: the item compared with nothing
	isNull() bool
}

type intItem string // digits, no leading zeros

func (a intItem) isNull() bool { return a == "0" || a == "" }

func (a intItem) cmp(o vitem) int {
	switch b := o.(type) {
	case nil:
		if a.isNull() {
			return 0
		}
		return 1
	case intItem:
		as, bs := string(a), string(b)
		if len(as) != len(bs) {
			return sign(len(as) - len(bs))
		}
		return strings.Compare(as, bs)
	default:
		return 1 // a number beats a qualifier or a sub-list
	}
}

var qualifiers = []string{"alpha", "beta", "milestone", "rc", "snapshot", "", "sp"}

const releaseIndex = "5"

type stringItem string

func newStringItem(s string, followedByDigit bool) stringItem {
	if followedByDigit && len(s) == 1 {
		switch s {
		case "a":
			s = "alpha"
		case "b":
			s = "beta"
		case "m":
			s = "milestone"
		}
	}
	switch s {
	case "ga", "final", "release":
		s = ""
	case "cr":
		s = "rc"
	}
	return stringItem(s)
}

func comparableQualifier(q string) string {
	for i, k := range qualifiers {
		if k == q {
			return fmt.Sprint(i)
		}
	}
	return fmt.Sprintf("%d-%s", len(qualifiers), q)
}

func (a stringItem) isNull() bool { return comparableQualifier(string(a)) == releaseIndex }

func (a stringItem) cmp(o vitem) int {
	switch b := o.(type) {
	case nil:
		return strings.Compare(comparableQualifier(string(a)), releaseIndex)
	case intItem:
		return -1
	case stringItem:
		return strings.Compare(comparableQualifier(string(a)), comparableQualifier(string(b)))
	default:
		return -1
	}
}

type listItem []vitem

func (a listItem) isNull() bool { return len(a) == 0 }

func (a listItem) cmp(o vitem) int {
	switch b := o.(type) {
	case nil:
		if len(a) == 0 {
			return 0
		}
		return a[0].cmp(nil)
	case intItem:
		return -1
	case stringItem:
		return 1
	case listItem:
		for i := 0; i < len(a) || i < len(b); i++ {
			var l, r vitem
			if i < len(a) {
				l = a[i]
			}
			if i < len(b) {
				r = b[i]
			}
			var c int
			switch {
			case l == nil && r == nil:
				c = 0
			case l == nil:
				c = -r.cmp(nil)
			default:
				c = l.cmp(r)
			}
			if c != 0 {
				return c
			}
		}
		return 0
	}
	return 0
}

func (a *listItem) normalize() {
	for i := len(*a) - 1; i >= 0; i-- {
		it := (*a)[i]
		if it.isNull() {
			*a = append((*a)[:i], (*a)[i+1:]...)
		} else if _, isList := it.(listItem); !isList {
			break
		}
	}
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

func parseItem(s string, isDigit bool) vitem {
	if isDigit {
		s = strings.TrimLeft(s, "0")
		if s == "" {
			s = "0"
		}
		return intItem(s)
	}
	return newStringItem(s, false)
}

// parseVersion is ComparableVersion's parse, as a tree of lists.
func parseVersion(v string) listItem {
	v = strings.ToLower(v)
	// Lists are built as pointers, so a nested list can grow after it's
	// been added to its parent; they're converted at the end.
	type node struct {
		items []any // vitem or *node
	}
	root := &node{}
	list := root
	stack := []*node{root}
	isDigit := false
	start := 0
	add := func(it any) { list.items = append(list.items, it) }
	push := func() {
		n := &node{}
		add(n)
		list = n
		stack = append(stack, n)
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == '.':
			if i == start {
				add(intItem("0"))
			} else {
				add(parseItem(v[start:i], isDigit))
			}
			start = i + 1
		case c == '-':
			if i == start {
				add(intItem("0"))
			} else {
				add(parseItem(v[start:i], isDigit))
			}
			start = i + 1
			push()
		case c >= '0' && c <= '9':
			if !isDigit && i > start {
				add(newStringItem(v[start:i], true))
				start = i
				push()
			}
			isDigit = true
		default:
			if isDigit && i > start {
				add(parseItem(v[start:i], true))
				start = i
				push()
			}
			isDigit = false
		}
	}
	if len(v) > start {
		add(parseItem(v[start:], isDigit))
	}
	var build func(n *node) listItem
	build = func(n *node) listItem {
		out := listItem{}
		for _, it := range n.items {
			if sub, ok := it.(*node); ok {
				out = append(out, build(sub))
			} else {
				out = append(out, it.(vitem))
			}
		}
		out.normalize()
		return out
	}
	return build(root)
}

// CompareVersions orders two Maven versions: <0, 0 or >0.
func CompareVersions(a, b string) int {
	return parseVersion(a).cmp(parseVersion(b))
}

// IsRange is whether a version is a range ([1.0,2.0), (,1.5], [1.2]...)
// rather than a plain (soft) version.
func IsRange(v string) bool { return strings.ContainsAny(v, "[(") }

type restriction struct {
	lower, upper         string
	lowerIncl, upperIncl bool
}

// parseRange is a range's restrictions; any of them may match.
func parseRange(v string) ([]restriction, error) {
	var out []restriction
	s := strings.ReplaceAll(v, " ", "")
	for s != "" {
		if s[0] != '[' && s[0] != '(' {
			return nil, fmt.Errorf("bad version range %q", v)
		}
		end := strings.IndexAny(s, "])")
		if end < 0 {
			return nil, fmt.Errorf("bad version range %q", v)
		}
		body := s[1:end]
		r := restriction{lowerIncl: s[0] == '[', upperIncl: s[end] == ']'}
		if lo, hi, ok := strings.Cut(body, ","); ok {
			r.lower, r.upper = lo, hi
		} else {
			if !r.lowerIncl || !r.upperIncl {
				return nil, fmt.Errorf("bad version range %q", v)
			}
			r.lower, r.upper = body, body
		}
		out = append(out, r)
		s = strings.TrimPrefix(s[end+1:], ",")
	}
	return out, nil
}

func (r restriction) contains(v string) bool {
	if r.lower != "" {
		c := CompareVersions(v, r.lower)
		if c < 0 || c == 0 && !r.lowerIncl {
			return false
		}
	}
	if r.upper != "" {
		c := CompareVersions(v, r.upper)
		if c > 0 || c == 0 && !r.upperIncl {
			return false
		}
	}
	return true
}

// HighestInRange is the highest of versions a range allows.
func HighestInRange(rng string, versions []string) (string, error) {
	rs, err := parseRange(rng)
	if err != nil {
		return "", err
	}
	best := ""
	for _, v := range versions {
		for _, r := range rs {
			if r.contains(v) {
				if best == "" || CompareVersions(v, best) > 0 {
					best = v
				}
				break
			}
		}
	}
	if best == "" {
		return "", fmt.Errorf("no available version is in %s", rng)
	}
	return best, nil
}
