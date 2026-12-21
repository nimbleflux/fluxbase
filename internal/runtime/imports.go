package runtime

import "strings"

// defaultExportKeyword is the ES module default-export statement. The runtime
// bridge looks for `default_handler` when it finds neither `handler` nor
// `main`; `export default async (req) => ...` declares no binding at all, so
// the most common way of writing an edge function never matched and failed
// with "No handler function found". Rewriting the statement into a const makes
// it reachable. Only column-zero lines are touched: exports are only valid at
// module top level.
func bindDefaultExport(code string) string {
	const keyword = "export default"
	lines := strings.Split(code, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, keyword) {
			continue
		}
		rest := line[len(keyword):]
		if rest != "" && isNameByte(rest[0]) {
			continue // e.g. "export defaulted"
		}
		lines[i] = "const default_handler =" + rest
	}
	return strings.Join(lines, "\n")
}

// isNameByte reports whether b can continue an identifier, i.e. the keyword is
// really the start of a longer name such as `exported`.
func isNameByte(b byte) bool {
	return b == '_' || b == '$' || b >= 0x80 || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// extractImports separates import/export statements from the rest of the code
// Import statements must be at the top level in ES modules
func extractImports(code string) (imports string, remaining string) {
	lines := strings.Split(code, "\n")
	var importLines []string
	var codeLines []string

	inMultilineDeclaration := false
	inMultilineExport := false
	braceCount := 0

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Check if we're starting a multi-line type/interface declaration
		if !inMultilineDeclaration && !inMultilineExport &&
			(strings.HasPrefix(trimmed, "export type ") ||
				strings.HasPrefix(trimmed, "export interface ") ||
				strings.HasPrefix(trimmed, "export enum ")) {
			inMultilineDeclaration = true
			braceCount = 0
			importLines = append(importLines, line)
			braceCount += strings.Count(line, "{") - strings.Count(line, "}")
			if braceCount == 0 {
				inMultilineDeclaration = false
			}
			continue
		}

		// If we're in a multi-line declaration, continue collecting lines
		if inMultilineDeclaration {
			importLines = append(importLines, line)
			braceCount += strings.Count(line, "{") - strings.Count(line, "}")
			if braceCount == 0 {
				inMultilineDeclaration = false
			}
			continue
		}

		// Check if we're starting a multi-line export { ... } statement
		if !inMultilineExport && strings.HasPrefix(trimmed, "export {") {
			braceCount = strings.Count(line, "{") - strings.Count(line, "}")
			importLines = append(importLines, line)
			if braceCount > 0 {
				// Opening brace without closing - multi-line export
				inMultilineExport = true
			}
			continue
		}

		// If we're in a multi-line export, continue collecting lines
		if inMultilineExport {
			importLines = append(importLines, line)
			braceCount += strings.Count(line, "{") - strings.Count(line, "}")
			if braceCount <= 0 {
				inMultilineExport = false
			}
			continue
		}

		// Extract single-line import/export statements
		if strings.HasPrefix(trimmed, "import ") ||
			strings.HasPrefix(trimmed, "import{") ||
			strings.HasPrefix(trimmed, "export * ") {
			importLines = append(importLines, line)
		} else {
			codeLines = append(codeLines, line)
		}
	}

	return strings.Join(importLines, "\n"), strings.Join(codeLines, "\n")
}
