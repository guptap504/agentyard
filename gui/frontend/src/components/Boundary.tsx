import { Component, type ReactNode } from "react";
import { Button } from "@/components/ui/button";

// Boundary keeps one part's crash to that part: it shows the error and a
// retry, and the rest of the app (the sidebar, the terminals) goes on.
export class Boundary extends Component<{ children: ReactNode; name: string }, { err: Error | null }> {
  state = { err: null as Error | null };

  static getDerivedStateFromError(err: Error) {
    return { err };
  }

  componentDidCatch(err: Error, info: { componentStack?: string | null }) {
    (window as any).__smErrors?.push(`${this.props.name}: ${err.message}\n${err.stack ?? ""}\n${info.componentStack ?? ""}`);
    console.error(err);
  }

  render() {
    if (!this.state.err) return this.props.children;
    return (
      <div className="m-6 max-w-xl rounded-lg border border-red-500/40 bg-red-500/5 p-4 text-sm">
        <p className="font-medium text-red-700 dark:text-red-300">The {this.props.name} hit a bug and stopped.</p>
        <pre className="mt-2 text-xs whitespace-pre-wrap text-muted-foreground">{this.state.err.message}</pre>
        <Button size="sm" variant="outline" className="mt-3" onClick={() => this.setState({ err: null })}>
          Try again
        </Button>
      </div>
    );
  }
}
