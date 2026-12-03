import React from "react";
import ReactDOM from "react-dom/client";
import { App } from "./App";
import { loadDesktopHosting } from "./api";
import "./styles.css";
import { registerServiceWorker, syncThemeColor } from "./pwa/register";

function render() {
  ReactDOM.createRoot(document.getElementById("root")!).render(
    <React.StrictMode>
      <App />
    </React.StrictMode>
  );
}

// The desktop app says first where AgentMux runs (this Mac or the hosted
// server), which decides how the Console signs in. Browsers skip this.
void loadDesktopHosting().finally(render);

syncThemeColor();
void registerServiceWorker();
