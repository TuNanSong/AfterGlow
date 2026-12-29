import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createBrowserRouter, RouterProvider } from "react-router-dom";
import App from "./App";
import { AuthProvider } from "./components/AuthContext";
import { BrandProvider } from "./components/Brand";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { ToastProvider } from "./components/Toast";
import "./index.css";

// A data router lets one guard cover links, keyboard shortcuts and history
// navigation. Keep the existing routes and auth lifecycle in App.
const router = createBrowserRouter([{
  path: "*",
  element: (
    <ErrorBoundary>
      <BrandProvider>
        <ToastProvider>
          <AuthProvider>
            <App />
          </AuthProvider>
        </ToastProvider>
      </BrandProvider>
    </ErrorBoundary>
  ),
}]);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ErrorBoundary>
      <RouterProvider router={router} />
    </ErrorBoundary>
  </StrictMode>,
);
