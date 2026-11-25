// Package frontend 内嵌前端构建产物 frontend/dist（由 vite build 生成）。
package frontend

import "embed"

//go:embed all:dist
var FS embed.FS
