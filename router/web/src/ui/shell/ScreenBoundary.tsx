import { Component, type ReactNode } from "react";
import { withSessions } from "../../state/side.ts";
import { Button, buttonVariants } from "@/components/ui/button";

interface Props {
  /** What the part shows (the route, the open file, the pending request): another value shows the part afresh. */
  resetKey: string;
  children: ReactNode;
  /** What stands in for the failed part. Without it: the notice of a failed screen. `retry` shows the part again. */
  fallback?: ReactNode | ((retry: () => void) => ReactNode);
  /** The notice's way out of a failed screen that has nothing around it to leave by (a full screen on a phone). */
  homeHref?: string;
  /** Told of each failure, so that what the failed part was holding can be let go (a waiting passkey prompt). */
  onError?: (error: unknown) => void;
}

interface State {
  failed: boolean;
  key: string;
}

/** How many parts could not be drawn so far. A screen that goes sees from it whether that is the reason. */
export const failures = { count: 0 };

/**
 * An error thrown while a part of the page renders stays in that part. Without it React takes the whole page down
 * (D-142). Every part has its own: the page as a whole and each sign-in screen (App.tsx), the sidebar, the screen, the
 * tabs and the open document (AppShell.tsx), the toasts, the dialogs and the passkey sheet (App.tsx). A part that
 * could not be downloaded fails the same way (part.tsx).
 */
export class ScreenBoundary extends Component<Props, State> {
  override state: State = { failed: false, key: this.props.resetKey };

  static getDerivedStateFromError(): Partial<State> {
    return { failed: true };
  }

  static getDerivedStateFromProps(props: Props, state: State): Partial<State> | null {
    return props.resetKey === state.key ? null : { failed: false, key: props.resetKey };
  }

  override componentDidCatch(error: unknown): void {
    failures.count++;
    this.props.onError?.(error);
  }

  private retry = (): void => this.setState({ failed: false });

  override render(): ReactNode {
    if (!this.state.failed) return this.props.children;
    const { fallback, homeHref } = this.props;
    if (fallback !== undefined) return typeof fallback === "function" ? fallback(this.retry) : fallback;
    return (
      <div data-slot="screen-error" role="alert" className="m-auto flex max-w-sm flex-col items-center gap-3 p-6 text-center type-row text-pretty text-foreground">
        <p className="type-title">This screen failed to show.</p>
        <p className="text-muted-foreground">The rest of the app still works. A reload usually brings the screen back.</p>
        <div className="flex flex-wrap justify-center gap-2">
          <Button onClick={() => location.reload()}>Reload</Button>
          {homeHref ? (
            <a href={homeHref} className={buttonVariants({ variant: "outline" })}>
              {withSessions() ? "Home" : "My workspace"}
            </a>
          ) : null}
        </div>
      </div>
    );
  }
}
