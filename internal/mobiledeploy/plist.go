package mobiledeploy

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

type dict = map[string]any
type node struct {
	XMLName  xml.Name
	Text     string `xml:",chardata"`
	Children []node `xml:",any"`
}

func plist(b []byte) (dict, error) {
	if bytes.HasPrefix(b, []byte("bplist00")) {
		return binaryPlist(b)
	}
	var n node
	if len(b) > 8<<20 || xml.Unmarshal(b, &n) != nil || n.XMLName.Local != "plist" || len(n.Children) != 1 {
		return nil, ErrInvalid
	}
	v, e := n.Children[0].value(0)
	m, ok := v.(dict)
	if !ok {
		return nil, ErrInvalid
	}
	return m, e
}

func (n node) value(depth int) (any, error) {
	if depth > 64 {
		return nil, ErrInvalid
	}
	v := n.Text
	switch n.XMLName.Local {
	case "dict":
		m := dict{}
		for i := 0; i < len(n.Children); i += 2 {
			k := n.Children[i]
			if i+1 >= len(n.Children) || k.XMLName.Local != "key" || m[k.Text] != nil {
				return nil, ErrInvalid
			}
			val, e := n.Children[i+1].value(depth + 1)
			if e != nil {
				return nil, e
			}
			m[k.Text] = val
		}
		return m, nil
	case "array":
		a := []any{}
		for _, child := range n.Children {
			x, e := child.value(depth + 1)
			if e != nil {
				return nil, e
			}
			a = append(a, x)
		}
		return a, nil
	case "true", "false":
		return n.XMLName.Local == "true", nil
	case "string":
		return v, nil
	case "integer":
		return strconv.ParseInt(v, 10, 64)
	case "real":
		return strconv.ParseFloat(v, 64)
	case "date":
		return time.Parse(time.RFC3339, v)
	case "data":
		return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(v), ""))
	}
	return nil, ErrInvalid
}

func encodePlist(m dict) []byte {
	var b bytes.Buffer
	b.WriteString(xml.Header + `<plist version="1.0">`)
	element := func(k, v string) {
		b.WriteString("<" + k + ">")
		xml.EscapeText(&b, []byte(v))
		b.WriteString("</" + k + ">")
	}
	var write func(any)
	write = func(x any) {
		switch v := x.(type) {
		case dict:
			b.WriteString("<dict>")
			for _, k := range slices.Sorted(maps.Keys(v)) {
				element("key", k)
				write(v[k])
			}
			b.WriteString("</dict>")
		case []any:
			b.WriteString("<array>")
			for _, item := range v {
				write(item)
			}
			b.WriteString("</array>")
		case string:
			element("string", v)
		case bool:
			b.WriteString("<" + strconv.FormatBool(v) + "/>")
		case int64:
			element("integer", strconv.FormatInt(v, 10))
		case float64:
			element("real", strconv.FormatFloat(v, 'g', -1, 64))
		case time.Time:
			element("date", v.UTC().Format(time.RFC3339Nano))
		case []byte:
			element("data", base64.StdEncoding.EncodeToString(v))
		}
	}
	write(m)
	b.WriteString("</plist>")
	return b.Bytes()
}

func array(v any) []any { a, _ := v.([]any); return a }

func str(v any) string { s, _ := v.(string); return s }

func has(v any, s string) bool {
	for _, x := range array(v) {
		if str(x) == s {
			return true
		}
	}
	return false
}
