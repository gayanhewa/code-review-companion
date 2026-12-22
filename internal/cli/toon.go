package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Covers the TOON shapes crc prints: flat objects and uniform tables.

func val(v any) string {
	s, ok := v.(string)
	if !ok {
		return fmt.Sprint(v)
	}
	_, numErr := strconv.ParseFloat(s, 64)
	if s == "" || numErr == nil || s == "true" || s == "false" || s == "null" ||
		s != strings.TrimSpace(s) || strings.HasPrefix(s, "-") || strings.ContainsAny(s, ",:\"\\\n\r\t[]{}") {
		return strconv.Quote(s)
	}
	return s
}

func obj(w io.Writer, name string, kv ...any) {
	fmt.Fprintf(w, "%s:\n", name)
	for i := 0; i+1 < len(kv); i += 2 {
		fmt.Fprintf(w, "  %s: %s\n", kv[i], val(kv[i+1]))
	}
}

func table(w io.Writer, name string, fields []string, rows [][]any) {
	fmt.Fprintf(w, "%s[%d]{%s}:\n", name, len(rows), strings.Join(fields, ","))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, c := range row {
			cells[i] = val(c)
		}
		fmt.Fprintf(w, "  %s\n", strings.Join(cells, ","))
	}
}

func help(w io.Writer, lines ...string) {
	fmt.Fprintf(w, "help[%d]:\n", len(lines))
	for _, l := range lines {
		fmt.Fprintf(w, "  %s\n", l)
	}
}
