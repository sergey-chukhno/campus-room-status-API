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
    body { margin: 0; transition: background-color 0.2s ease, color 0.2s ease; }
    #theme-switcher {
      position: fixed;
      top: 12px;
      right: 16px;
      z-index: 9999;
      display: inline-flex;
      gap: 4px;
      padding: 4px;
      border-radius: 8px;
      border: 1px solid #cbd5e1;
      background: #ffffff;
      box-shadow: 0 2px 6px rgba(0,0,0,0.12);
    }
    #theme-switcher button {
      padding: 5px 10px;
      border-radius: 5px;
      border: 1px solid transparent;
      background: transparent;
      color: #334155;
      font: 600 12px/1.2 -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      cursor: pointer;
    }
    #theme-switcher button.active {
      background: #0f172a;
      color: #f8fafc;
    }

    /* Dark Mode */
    html[data-theme="dark"], html[data-theme="dark"] body { background: #0f172a; color: #e2e8f0; }
    html[data-theme="dark"] #theme-switcher { background: #1e293b; border-color: #475569; }
    html[data-theme="dark"] #theme-switcher button { color: #cbd5e1; }
    html[data-theme="dark"] #theme-switcher button.active { background: #38bdf8; color: #0f172a; }
    html[data-theme="dark"] .swagger-ui { color: #e2e8f0; }
    html[data-theme="dark"] .swagger-ui .info .title,
    html[data-theme="dark"] .swagger-ui .info p,
    html[data-theme="dark"] .swagger-ui .info li,
    html[data-theme="dark"] .swagger-ui .opblock-tag,
    html[data-theme="dark"] .swagger-ui .opblock-tag small,
    html[data-theme="dark"] .swagger-ui .opblock-summary-path,
    html[data-theme="dark"] .swagger-ui .opblock-summary-description,
    html[data-theme="dark"] .swagger-ui .opblock-description-wrapper p,
    html[data-theme="dark"] .swagger-ui .response-col_status,
    html[data-theme="dark"] .swagger-ui .response-col_description,
    html[data-theme="dark"] .swagger-ui .parameter__name,
    html[data-theme="dark"] .swagger-ui .parameter__type,
    html[data-theme="dark"] .swagger-ui table thead tr th,
    html[data-theme="dark"] .swagger-ui table thead tr td,
    html[data-theme="dark"] .swagger-ui .tab li,
    html[data-theme="dark"] .swagger-ui .model-title,
    html[data-theme="dark"] .swagger-ui .model,
    html[data-theme="dark"] .swagger-ui .prop-type,
    html[data-theme="dark"] .swagger-ui label,
    html[data-theme="dark"] .swagger-ui h4,
    html[data-theme="dark"] .swagger-ui h5 { color: #e2e8f0; }
    html[data-theme="dark"] .swagger-ui .info a { color: #38bdf8; }
    html[data-theme="dark"] .swagger-ui .scheme-container { background: #1e293b; box-shadow: none; border-bottom: 1px solid #334155; }
    html[data-theme="dark"] .swagger-ui .opblock-tag { border-bottom-color: #334155; }
    html[data-theme="dark"] .swagger-ui .opblock { background: #1e293b; border-color: #334155; }
    html[data-theme="dark"] .swagger-ui .opblock .opblock-section-header { background: #0f172a; border-bottom: 1px solid #334155; }
    html[data-theme="dark"] .swagger-ui .opblock .opblock-section-header h4 { color: #f8fafc; }
    html[data-theme="dark"] .swagger-ui .opblock-body pre.microlight { background: #020617 !important; color: #e2e8f0 !important; border: 1px solid #334155; }
    html[data-theme="dark"] .swagger-ui section.models { border-color: #334155; background: #1e293b; }
    html[data-theme="dark"] .swagger-ui section.models h4 { border-bottom-color: #334155; }
    html[data-theme="dark"] .swagger-ui .model-box { background: #0f172a; }
    html[data-theme="dark"] .swagger-ui select,
    html[data-theme="dark"] .swagger-ui input[type=text],
    html[data-theme="dark"] .swagger-ui input[type=password],
    html[data-theme="dark"] .swagger-ui textarea { background: #0f172a; color: #f8fafc; border-color: #475569; }
    html[data-theme="dark"] .swagger-ui .btn { color: #e2e8f0; border-color: #475569; background: #1e293b; }
    html[data-theme="dark"] .swagger-ui .btn.authorize { color: #4ade80; border-color: #4ade80; }
    html[data-theme="dark"] .swagger-ui .btn.authorize svg { fill: #4ade80; }
    html[data-theme="dark"] .swagger-ui .dialog-ux .modal-ux { background: #1e293b; border-color: #475569; }
    html[data-theme="dark"] .swagger-ui .dialog-ux .modal-ux-header { border-bottom-color: #334155; }
    html[data-theme="dark"] .swagger-ui .dialog-ux .modal-ux-header h3 { color: #f8fafc; }
    html[data-theme="dark"] .swagger-ui svg.arrow { fill: #cbd5e1; }

    /* Dev Terminal Mode */
    html[data-theme="terminal"], html[data-theme="terminal"] body {
      background: #050a05;
      color: #33ff66;
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    html[data-theme="terminal"] #theme-switcher { background: #091409; border-color: #1f5c2e; }
    html[data-theme="terminal"] #theme-switcher button {
      color: #22c55e;
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    }
    html[data-theme="terminal"] #theme-switcher button.active { background: #33ff66; color: #050a05; }
    html[data-theme="terminal"] .swagger-ui,
    html[data-theme="terminal"] .swagger-ui * {
      font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace !important;
    }
    html[data-theme="terminal"] .swagger-ui .info .title { color: #33ff66; text-shadow: 0 0 8px rgba(51,255,102,0.35); }
    html[data-theme="terminal"] .swagger-ui .info p,
    html[data-theme="terminal"] .swagger-ui .info li,
    html[data-theme="terminal"] .swagger-ui .opblock-tag,
    html[data-theme="terminal"] .swagger-ui .opblock-tag small,
    html[data-theme="terminal"] .swagger-ui .opblock-summary-path,
    html[data-theme="terminal"] .swagger-ui .opblock-summary-description,
    html[data-theme="terminal"] .swagger-ui .opblock-description-wrapper p,
    html[data-theme="terminal"] .swagger-ui .response-col_status,
    html[data-theme="terminal"] .swagger-ui .response-col_description,
    html[data-theme="terminal"] .swagger-ui .parameter__name,
    html[data-theme="terminal"] .swagger-ui .parameter__type,
    html[data-theme="terminal"] .swagger-ui table thead tr th,
    html[data-theme="terminal"] .swagger-ui table thead tr td,
    html[data-theme="terminal"] .swagger-ui .tab li,
    html[data-theme="terminal"] .swagger-ui .model-title,
    html[data-theme="terminal"] .swagger-ui .model,
    html[data-theme="terminal"] .swagger-ui .prop-type,
    html[data-theme="terminal"] .swagger-ui label,
    html[data-theme="terminal"] .swagger-ui h4,
    html[data-theme="terminal"] .swagger-ui h5 { color: #86efac; }
    html[data-theme="terminal"] .swagger-ui .info a { color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .scheme-container { background: #091409; box-shadow: none; border-bottom: 1px solid #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui .opblock-tag { border-bottom-color: #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui .opblock { background: #091409; border-color: #1f5c2e; border-radius: 2px; }
    html[data-theme="terminal"] .swagger-ui .opblock .opblock-summary-method { background: #14532d !important; color: #33ff66 !important; border: 1px solid #33ff66; }
    html[data-theme="terminal"] .swagger-ui .opblock .opblock-section-header { background: #050a05; border-bottom: 1px solid #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui .opblock .opblock-section-header h4 { color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .opblock-body pre.microlight { background: #020502 !important; color: #33ff66 !important; border: 1px solid #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui section.models { border-color: #1f5c2e; background: #091409; }
    html[data-theme="terminal"] .swagger-ui section.models h4 { border-bottom-color: #1f5c2e; color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .model-box { background: #050a05; }
    html[data-theme="terminal"] .swagger-ui select,
    html[data-theme="terminal"] .swagger-ui input[type=text],
    html[data-theme="terminal"] .swagger-ui input[type=password],
    html[data-theme="terminal"] .swagger-ui textarea { background: #050a05; color: #33ff66; border-color: #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui .btn { color: #33ff66; border-color: #1f5c2e; background: #091409; }
    html[data-theme="terminal"] .swagger-ui .btn.authorize { color: #33ff66; border-color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .btn.authorize svg { fill: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .dialog-ux .modal-ux { background: #091409; border-color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui .dialog-ux .modal-ux-header { border-bottom-color: #1f5c2e; }
    html[data-theme="terminal"] .swagger-ui .dialog-ux .modal-ux-header h3 { color: #33ff66; }
    html[data-theme="terminal"] .swagger-ui svg.arrow { fill: #33ff66; }
  </style>
</head>
<body>
  <div id="theme-switcher" role="group" aria-label="Color theme">
    <button type="button" data-theme-btn="light">Light</button>
    <button type="button" data-theme-btn="dark">Dark</button>
    <button type="button" data-theme-btn="terminal">&gt;_ Terminal</button>
  </div>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    (function () {
      var key = "rsc-swagger-theme";
      var root = document.documentElement;
      var buttons = document.querySelectorAll("[data-theme-btn]");

      function apply(theme) {
        if (theme !== "light" && theme !== "dark" && theme !== "terminal") {
          theme = "light";
        }
        root.setAttribute("data-theme", theme);
        buttons.forEach(function (btn) {
          btn.classList.toggle("active", btn.getAttribute("data-theme-btn") === theme);
        });
      }

      var saved = localStorage.getItem(key);
      var initial = saved || (window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
      apply(initial);

      buttons.forEach(function (btn) {
        btn.addEventListener("click", function () {
          var next = btn.getAttribute("data-theme-btn");
          localStorage.setItem(key, next);
          apply(next);
        });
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
