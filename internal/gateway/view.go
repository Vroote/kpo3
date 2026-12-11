package gateway

import (
	"embed"
	"html/template"
	"time"
)

//go:embed summary.html
var views embed.FS

var summaryPage = template.Must(template.New("summary.html").
	Funcs(template.FuncMap{"formatDate": func(value time.Time) string {
		return value.UTC().Format("02.01.2006 15:04 UTC")
	}}).ParseFS(views, "summary.html"))
