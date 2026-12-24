package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// jvalue is an order-preserving JSON value for read-modify-write of Claude's settings files.
type jvalue struct {
	kind byte // 'o' object, 'a' array, 's' string, 'n' number, 'b' bool, 'z' null
	obj  []jfield
	arr  []*jvalue
	str  string
	num  json.Number
	b    bool
}

type jfield struct {
	key string
	val *jvalue
}

func jstr(s string) *jvalue     { return &jvalue{kind: 's', str: s} }
func jobj() *jvalue             { return &jvalue{kind: 'o'} }
func jarr(v ...*jvalue) *jvalue { return &jvalue{kind: 'a', arr: v} }
func jnum(n string) *jvalue     { return &jvalue{kind: 'n', num: json.Number(n)} }

// parseJSON parses exactly one JSON value. The byte order mark that some editors put before it is skipped.
func parseJSON(data []byte) (*jvalue, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (*jvalue, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			v := jobj()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, errors.New("object key is not a string")
				}
				val, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				v.set(key, val)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return v, nil
		case '[':
			v := jarr()
			for dec.More() {
				el, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				v.arr = append(v.arr, el)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return v, nil
		}
		return nil, errors.New("unexpected delimiter")
	case string:
		return jstr(t), nil
	case json.Number:
		return &jvalue{kind: 'n', num: t}, nil
	case bool:
		return &jvalue{kind: 'b', b: t}, nil
	case nil:
		return &jvalue{kind: 'z'}, nil
	}
	return nil, errors.New("unexpected token")
}

func (v *jvalue) isObj() bool { return v != nil && v.kind == 'o' }
func (v *jvalue) isArr() bool { return v != nil && v.kind == 'a' }

// fields are the keys of an object with their values; none for anything else.
func (v *jvalue) fields() []jfield {
	if !v.isObj() {
		return nil
	}
	return v.obj
}

// entries are the elements of a list; none for anything else.
func (v *jvalue) entries() []*jvalue {
	if !v.isArr() {
		return nil
	}
	return v.arr
}

func (v *jvalue) get(key string) *jvalue {
	if !v.isObj() {
		return nil
	}
	for _, f := range v.obj {
		if f.key == key {
			return f.val
		}
	}
	return nil
}

// set replaces the value of key in place or appends it.
func (v *jvalue) set(key string, val *jvalue) {
	for i := range v.obj {
		if v.obj[i].key == key {
			v.obj[i].val = val
			return
		}
	}
	v.obj = append(v.obj, jfield{key: key, val: val})
}

func (v *jvalue) del(key string) bool {
	for i := range v.obj {
		if v.obj[i].key == key {
			v.obj = append(v.obj[:i], v.obj[i+1:]...)
			return true
		}
	}
	return false
}

func (v *jvalue) clone() *jvalue {
	if v == nil {
		return nil
	}
	c := *v
	c.obj = make([]jfield, len(v.obj))
	for i, f := range v.obj {
		c.obj[i] = jfield{key: f.key, val: f.val.clone()}
	}
	c.arr = make([]*jvalue, len(v.arr))
	for i, el := range v.arr {
		c.arr[i] = el.clone()
	}
	return &c
}

// encode writes JSON.stringify(v, null, 2) style output with a trailing newline.
func (v *jvalue) encode() []byte {
	var b bytes.Buffer
	v.write(&b, 0)
	b.WriteByte('\n')
	return b.Bytes()
}

func writeString(b *bytes.Buffer, s string) {
	raw, _ := contract.Marshal(s)
	b.Write(raw)
}

func (v *jvalue) write(b *bytes.Buffer, depth int) {
	indent := func(d int) {
		b.WriteByte('\n')
		b.WriteString(strings.Repeat("  ", d))
	}
	switch v.kind {
	case 'o':
		if len(v.obj) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		for i, f := range v.obj {
			if i > 0 {
				b.WriteByte(',')
			}
			indent(depth + 1)
			writeString(b, f.key)
			b.WriteString(": ")
			f.val.write(b, depth+1)
		}
		indent(depth)
		b.WriteByte('}')
	case 'a':
		if len(v.arr) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		for i, el := range v.arr {
			if i > 0 {
				b.WriteByte(',')
			}
			indent(depth + 1)
			el.write(b, depth+1)
		}
		indent(depth)
		b.WriteByte(']')
	case 's':
		writeString(b, v.str)
	case 'n':
		b.WriteString(v.num.String())
	case 'b':
		if v.b {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	default:
		b.WriteString("null")
	}
}

// pointer appends JSON-pointer-escaped segments to base.
func pointer(base string, segs ...string) string {
	for _, s := range segs {
		base += "/" + strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
	}
	return base
}
