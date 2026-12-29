import { Component, type ErrorInfo, type ReactNode } from "react";
import { Button } from "./ui";

export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    if (import.meta.env.DEV) console.error("AfterGlow", error, info.componentStack);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <main className="app-background flex min-h-dvh items-center justify-center p-6">
        <section className="linen-panel w-full max-w-sm p-6" role="alert">
          <h1 className="font-serif-cn text-2xl font-medium text-[#14161f]">页面未能加载</h1>
          <p className="mt-2 text-sm leading-6 text-[#4a4e5c]">重新载入后，未保存的内容可能丢失。</p>
          <div className="mt-6 flex flex-wrap justify-end gap-3">
            <Button variant="secondary" onClick={() => window.location.reload()}>重新载入</Button>
            <Button onClick={() => this.setState({ failed: false })}>重试</Button>
          </div>
        </section>
      </main>
    );
  }
}
