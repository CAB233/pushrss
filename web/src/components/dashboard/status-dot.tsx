import { cn } from "../../lib/utils.ts";
import type { FeedStatus } from "../../lib/types.ts";

const STYLES: Record<FeedStatus, { dot: string; ring: string; label: string }> =
  {
    ok: {
      dot: "bg-emerald-600 dark:bg-emerald-500",
      ring: "ring-emerald-600/15 dark:ring-emerald-500/20",
      label: "正常",
    },
    error: {
      dot: "bg-destructive",
      ring: "ring-destructive/20",
      label: "异常",
    },
    pending: {
      dot: "bg-muted-foreground/45",
      ring: "ring-muted-foreground/15",
      label: "待抓取",
    },
  };

export function StatusDot({
  status,
  disabled = false,
  decorative = false,
  className,
}: {
  status: FeedStatus;
  disabled?: boolean;
  decorative?: boolean;
  className?: string;
}) {
  const style = disabled
    ? {
      dot: "bg-muted-foreground/35",
      ring: "ring-transparent",
      label: "已停用",
    }
    : STYLES[status];

  return (
    <span
      className={cn(
        "relative inline-flex size-2.5 shrink-0 items-center justify-center",
        className,
      )}
      aria-hidden={decorative || undefined}
      title={decorative ? undefined : style.label}
    >
      <span
        data-slot="status-dot"
        data-status={status}
        data-disabled={disabled ? "true" : undefined}
        className={cn(
          "inline-flex size-2 rounded-full ring-[3px]",
          style.dot,
          style.ring,
        )}
      />
      {!decorative && <span className="sr-only">{style.label}</span>}
    </span>
  );
}
