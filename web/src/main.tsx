/*! d648af802c19e74fda7680555f20af8b */
import React from "react";
import ReactDOM from "react-dom/client";
import "./styles/theme.css";
import { App } from "./App";

const rootEl = document.getElementById("root");
if (rootEl) {
  ReactDOM.createRoot(rootEl).render(
    <React.StrictMode>
      <App />
    </React.StrictMode>,
  );
}
