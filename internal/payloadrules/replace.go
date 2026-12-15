package payloadrules

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type compiledReplacement struct {
	from        string
	replacement string
	re          *regexp.Regexp
	isRegex     bool
	invalid     bool
}

func compileReplacements(entries []config.PayloadReplacement) []compiledReplacement {
	out := make([]compiledReplacement, 0, len(entries))
	for _, entry := range entries {
		src, repl, isRegex, err := entry.Resolve()
		if err != nil {
			out = append(out, compiledReplacement{invalid: true})
			continue
		}
		if !isRegex {
			out = append(out, compiledReplacement{from: src, replacement: repl})
			continue
		}
		re, errCompile := regexp.Compile(src)
		if errCompile != nil {
			out = append(out, compiledReplacement{from: src, isRegex: true, invalid: true})
			continue
		}
		out = append(out, compiledReplacement{from: src, replacement: repl, re: re, isRegex: true})
	}
	return out
}

func applyCompiledReplacements(input string, compiled []compiledReplacement) (output string, changed bool, hadInvalidRegex bool) {
	cur := input
	for _, item := range compiled {
		if item.invalid {
			hadInvalidRegex = true
			continue
		}
		var next string
		if item.isRegex {
			next = item.re.ReplaceAllString(cur, item.replacement)
		} else {
			next = strings.ReplaceAll(cur, item.from, item.replacement)
		}
		if next != cur {
			cur = next
			changed = true
		}
	}
	return cur, changed, hadInvalidRegex
}

func applyReplaceRule(body []byte, root string, rule *config.PayloadReplaceRule, trace *tracer) []byte {
	if rule == nil || len(rule.Replacements) == 0 {
		return body
	}
	if err := rule.Validate(); err != nil {
		trace.skip(joinPath(root, "target"), SkipInvalidTarget)
		return body
	}
	compiled := compileReplacements(rule.Replacements)
	out := body

	if rule.Target.Paths != nil {
		for _, rawPath := range rule.Target.Paths {
			fullPath := joinPath(root, rawPath)
			if fullPath == "" {
				trace.skip(rawPath, SkipInvalidPath)
				continue
			}
			val := gjson.GetBytes(out, fullPath)
			if !val.Exists() {
				trace.skip(fullPath, SkipAbsent)
				continue
			}
			if val.Type != gjson.String {
				trace.skip(fullPath, SkipNonString)
				continue
			}
			rewritten, changed, badRegex := applyCompiledReplacements(val.String(), compiled)
			if !changed {
				if badRegex {
					trace.skip(fullPath, SkipInvalidRegex)
				} else {
					trace.skip(fullPath, SkipNoMatch)
				}
				continue
			}
			updated, err := sjson.SetBytes(out, fullPath, rewritten)
			if err != nil {
				trace.skip(fullPath, SkipInvalidPath)
				continue
			}
			out = updated
			trace.replaced(fullPath, out)
		}
		return out
	}

	slots := collectRoleTextSlots(out, root, rule.Target.Role)
	posFilter := make(map[int]struct{}, len(rule.Target.Positions))
	for _, p := range rule.Target.Positions {
		if p >= 1 {
			posFilter[p] = struct{}{}
		}
	}

	matchedAnySlot := false
	for idx, slotPaths := range slots {
		pos := idx + 1
		if !rule.Target.All {
			if _, ok := posFilter[pos]; !ok {
				continue
			}
		}
		matchedAnySlot = true
		for _, textPath := range slotPaths {
			val := gjson.GetBytes(out, textPath)
			if !val.Exists() || val.Type != gjson.String {
				continue
			}
			rewritten, changed, badRegex := applyCompiledReplacements(val.String(), compiled)
			if !changed {
				if badRegex {
					trace.skip(textPath, SkipInvalidRegex)
				} else {
					trace.skip(textPath, SkipNoMatch)
				}
				continue
			}
			updated, err := sjson.SetBytes(out, textPath, rewritten)
			if err != nil {
				trace.skip(textPath, SkipInvalidPath)
				continue
			}
			out = updated
			trace.replaced(textPath, out)
		}
	}
	if !matchedAnySlot {
		trace.skip(joinPath(root, rule.Target.Role), SkipAbsent)
	}
	return out
}

// collectRoleTextSlots returns one entry per message of the given role in body
// (under root), where each entry lists the JSON paths of editable text strings
// belonging to that message. Messages of that role without editable text still
// occupy a position slot so 1-based indexing stays deterministic.
func collectRoleTextSlots(body []byte, root, role string) [][]string {
	var slots [][]string

	if role == "system" {
		if sysPath := joinPath(root, "system"); gjson.GetBytes(body, sysPath).Exists() {
			slots = append(slots, collectContentTextPaths(body, sysPath))
		}
		if instrPath := joinPath(root, "instructions"); gjson.GetBytes(body, instrPath).Exists() {
			if gjson.GetBytes(body, instrPath).Type == gjson.String {
				slots = append(slots, []string{instrPath})
			} else {
				slots = append(slots, nil)
			}
		}
		for _, sysKey := range []string{"systemInstruction", "system_instruction"} {
			p := joinPath(root, sysKey)
			if gjson.GetBytes(body, p).Exists() {
				slots = append(slots, collectGeminiPartsTextPaths(body, p+".parts"))
			}
		}
	}

	msgsPath := joinPath(root, "messages")
	if msgs := gjson.GetBytes(body, msgsPath); msgs.IsArray() {
		arr := msgs.Array()
		for i := range arr {
			if arr[i].Get("role").String() != role {
				continue
			}
			contentPath := msgsPath + "." + strconv.Itoa(i) + ".content"
			slots = append(slots, collectContentTextPaths(body, contentPath))
		}
	}

	inputPath := joinPath(root, "input")
	if input := gjson.GetBytes(body, inputPath); input.Exists() {
		if input.Type == gjson.String && role == "user" {
			slots = append(slots, []string{inputPath})
		} else if input.IsArray() {
			arr := input.Array()
			for i := range arr {
				itemPath := inputPath + "." + strconv.Itoa(i)
				if arr[i].Type == gjson.String && role == "user" {
					slots = append(slots, []string{itemPath})
					continue
				}
				itemRole := arr[i].Get("role").String()
				if itemRole == role {
					slots = append(slots, collectContentTextPaths(body, itemPath+".content"))
				} else if itemRole == "" && role == "user" && arr[i].Get("type").String() == "input_text" {
					if arr[i].Get("text").Type == gjson.String {
						slots = append(slots, []string{itemPath + ".text"})
					} else {
						slots = append(slots, nil)
					}
				}
			}
		}
	}

	if role == "user" {
		contentsPath := joinPath(root, "contents")
		if contents := gjson.GetBytes(body, contentsPath); contents.IsArray() {
			arr := contents.Array()
			for i := range arr {
				r := arr[i].Get("role").String()
				if r != "" && r != "user" {
					continue
				}
				slots = append(slots, collectGeminiPartsTextPaths(body, contentsPath+"."+strconv.Itoa(i)+".parts"))
			}
		}
	}

	return slots
}

func collectContentTextPaths(body []byte, contentPath string) []string {
	val := gjson.GetBytes(body, contentPath)
	if !val.Exists() {
		return nil
	}
	if val.Type == gjson.String {
		return []string{contentPath}
	}
	if !val.IsArray() {
		return nil
	}
	var paths []string
	arr := val.Array()
	for i := range arr {
		partPath := contentPath + "." + strconv.Itoa(i)
		if arr[i].Type == gjson.String {
			paths = append(paths, partPath)
			continue
		}
		switch arr[i].Get("type").String() {
		case "text", "input_text":
			if arr[i].Get("text").Type == gjson.String {
				paths = append(paths, partPath+".text")
			}
		}
	}
	return paths
}

func collectGeminiPartsTextPaths(body []byte, partsPath string) []string {
	parts := gjson.GetBytes(body, partsPath)
	if !parts.IsArray() {
		return nil
	}
	var paths []string
	arr := parts.Array()
	for i := range arr {
		if arr[i].Get("thought").Bool() {
			continue
		}
		if arr[i].Get("text").Type == gjson.String {
			paths = append(paths, partsPath+"."+strconv.Itoa(i)+".text")
		}
	}
	return paths
}
