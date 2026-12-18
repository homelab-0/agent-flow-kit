package evidence

import (
	"path"
	"regexp"
	"strings"
)

// Area names are the only prompt-derived values accepted by the project
// journal for specialty learning. A request spanning areas stays general.
func ValidArea(name string) bool {
	switch name {
	case "go", "python", "rust", "frontend", "backend", "database", "infrastructure", "docs":
		return true
	}
	return false
}

func fileArea(file string) string {
	base := strings.ToLower(path.Base(file))
	switch base {
	case "go.mod", "go.sum":
		return "go"
	case "pyproject.toml", "requirements.txt":
		return "python"
	case "cargo.toml", "cargo.lock":
		return "rust"
	case "dockerfile", "compose.yaml", "docker-compose.yml", "docker-compose.yaml":
		return "infrastructure"
	}
	switch path.Ext(base) {
	case ".go":
		return "go"
	case ".py", ".pyi":
		return "python"
	case ".rs":
		return "rust"
	case ".tsx", ".jsx", ".css", ".scss", ".html", ".vue", ".svelte":
		return "frontend"
	case ".sql":
		return "database"
	case ".tf", ".tfvars":
		return "infrastructure"
	case ".md", ".mdx", ".rst":
		return "docs"
	}
	return ""
}

var areaTokens = regexp.MustCompile(`[[:alnum:]_./-]+`)
var goWork = regexp.MustCompile(`(?i)\bgo\s+(test|build|vet|mod|fmt|package|module|code|backend|file|server|handler|function|service|compiler|parser)\b`)

// TaskArea is a bounded local heuristic. Do not open paths or derive
// arbitrary identifiers from user text, project files or model replies.
func TaskArea(prompt string) string {
	return new(Tracker).TaskArea(prompt)
}

// TaskArea also considers observed file edits on the completed attempt.
// Conflicting recognized edits or a truncated sample veto attribution.
func (t *Tracker) TaskArea(prompt string) string {
	if len(prompt) > 16<<10 || t.report.Edits > len(t.edits) {
		return ""
	}
	area := ""
	add := func(a string) bool {
		if a == "" || a == area {
			return true
		}
		if area != "" {
			return false
		}
		area = a
		return true
	}
	if goWork.MatchString(prompt) {
		area = "go"
	}
	backend := false
	for _, word := range areaTokens.FindAllString(strings.ToLower(prompt), -1) {
		word = strings.TrimRight(word, ".")
		var a string
		switch word {
		case "golang", "gofmt", "goroutine", "goroutines":
			a = "go"
		case "python", "pytest", "django", "fastapi":
			a = "python"
		case "rust", "cargo", "rustc":
			a = "rust"
		case "react", "reactjs", "vue", "svelte", "frontend", "front-end", "css", "html", "tailwind":
			a = "frontend"
		case "backend", "back-end":
			backend = true
		case "postgres", "postgresql", "mysql", "sql", "sqlite", "database":
			a = "database"
		case "docker", "terraform", "kubernetes", "k8s", "helm":
			a = "infrastructure"
		case "documentation", "docs", "markdown", "readme":
			a = "docs"
		default:
			a = fileArea(word)
		}
		if !add(a) {
			return ""
		}
	}
	promptArea := area
	for _, file := range t.edits {
		// Both native decoders shorten long display paths with an
		// ellipsis. The hidden suffix could contradict the prompt.
		if strings.HasSuffix(file, "…") || !add(fileArea(file)) {
			return ""
		}
	}
	// A generic backend cue can qualify a language-specific request.
	if backend {
		switch area {
		case "":
			return "backend"
		case "go", "python", "rust":
			if promptArea == "" {
				return "backend"
			}
		default:
			return ""
		}
	}
	return area
}
