package httpapi

import (
	"net/http"

	"github.com/sergey-chukhno/campus-room-status-API/openapi"
)

const swaggerUIHTML = `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>RoomStatusCampus API — Swagger UI</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css" />
  <style>
    body { margin: 0; transition: background-color 0.2s ease; }
    #theme-toggle {
      position: fixed;
      top: 12px;
      right: 16px;
      z-index: 9999;
      padding: 6px 12px;
      border-radius: 6px;
      border: 1px solid #cbd5e1;
      background: #ffffff;
      color: #0f172a;
      font: 600 13px/1.2 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      cursor: pointer;
      box-shadow: 0 2px 6px rgba(0,0,0,0.12);
    }
    html.dark-mode { background: #111827; }
    html.dark-mode #swagger-ui { filter: invert(88%) hue-rotate(180deg); }
    html.dark-mode #swagger-ui img,
    html.dark-mode #swagger-ui svg { filter: invert(100%) hue-rotate(180deg); }
    html.dark-mode #theme-toggle {
      background: #1e293b;
      color: #f8fafc;
      border-color: #475569;
    }
  </style>
</head>
<body>
  <button id="theme-toggle" type="button" aria-label="Toggle color theme">Dark Mode</button>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    (function () {
      var key = "rsc-swagger-theme";
      var root = document.documentElement;
      var btn = document.getElementById("theme-toggle");

      function apply(dark) {
        root.classList.toggle("dark-mode", dark);
        btn.textContent = dark ? "Light Mode" : "Dark Mode";
      }

      var saved = localStorage.getItem(key);
      var isDark = saved ? saved === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;
      apply(isDark);

      btn.addEventListener("click", function () {
        isDark = !isDark;
        localStorage.setItem(key, isDark ? "dark" : "light");
        apply(isDark);
      });
    })();

    window.onload = function () {
      window.ui = SwaggerUIBundle({
        url: "/openapi.yaml",
        dom_id: "#swagger-ui",
        deepLinking: true,
        presets: [SwaggerUIBundle.presets.apis]
      });
    };
  </script>
</body>
</html>
`

func serveOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapi.SpecYAML)
}

func serveSwaggerUI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(swaggerUIHTML))
}
