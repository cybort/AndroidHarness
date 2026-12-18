package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

type mcpHeaderParam struct {
	name, typ string
	path      []string
}

// Compile annotations only from inputSchema and only on direct property chains.
func compileMCPHeaders(schema any) ([]mcpHeaderParam, error) {
	var fields []mcpHeaderParam
	names := map[string]bool{}
	var walk func(any, []string, bool) error
	walk = func(value any, path []string, valid bool) error {
		switch n := value.(type) {
		case map[string]any:
			if raw, ok := n["x-mcp-header"]; ok {
				name, ok := raw.(string)
				typ := str(n["type"])
				if !ok || !valid || len(path) == 0 || name == "" || strings.IndexFunc(name, func(c rune) bool {
					return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c))
				}) >= 0 || names[strings.ToLower(name)] || (typ != "string" && typ != "integer" && typ != "boolean") {
					return errors.New("invalid x-mcp-header annotation")
				}
				names[strings.ToLower(name)] = true
				fields = append(fields, mcpHeaderParam{name, typ, path})
			}
			for k, v := range n {
				if k == "properties" {
					for prop, child := range obj(v) {
						next := append(append([]string{}, path...), prop)
						if err := walk(child, next, valid); err != nil {
							return err
						}
					}
				} else if k != "x-mcp-header" {
					// An annotation under a composition, array or other schema location is invalid.
					if err := walk(v, path, false); err != nil {
						return err
					}
				}
			}
		case []any:
			for _, child := range n {
				if err := walk(child, path, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(schema, nil, true); err != nil {
		return nil, err
	}
	return fields, nil
}

func setMCPParamHeaders(headers http.Header, fields []mcpHeaderParam, arguments Obj) error {
	for _, f := range fields {
		var v any = arguments
		present := true
		for _, name := range f.path {
			v, present = obj(v)[name]
			if !present {
				break
			}
		}
		if !present || v == nil {
			continue
		}
		var s string
		switch f.typ {
		case "string":
			var ok bool
			s, ok = v.(string)
			if !ok {
				return fmt.Errorf("invalid string for MCP parameter header %s", f.name)
			}
		case "boolean":
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("invalid boolean for MCP parameter header %s", f.name)
			}
			s = strconv.FormatBool(b)
		case "integer":
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			n, err := strconv.ParseFloat(string(b), 64)
			if err != nil || math.Trunc(n) != n || math.Abs(n) > 9007199254740991 {
				return fmt.Errorf("invalid integer for MCP parameter header %s", f.name)
			}
			s = strconv.FormatInt(int64(n), 10)
		}
		headers.Set("Mcp-Param-"+f.name, encodeMCPHeader(s))
	}
	return nil
}
