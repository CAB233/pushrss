import {
  Empty,
  EmptyContent,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from "../ui/empty.tsx";

export function EmptyState({
  title,
  description,
  action,
  icon,
}: {
  title: string;
  description: string;
  action?: React.ReactNode;
  icon?: React.ReactNode;
}) {
  return (
    <Empty className="px-6 py-14">
      <EmptyHeader className="gap-2.5">
        {icon && (
          <EmptyMedia
            variant="icon"
            className="mb-1 size-11 rounded-full bg-muted/80 text-muted-foreground [&_svg:not([class*='size-'])]:size-5"
          >
            {icon}
          </EmptyMedia>
        )}
        <EmptyTitle className="text-[15px] font-medium text-foreground">
          {title}
        </EmptyTitle>
        <EmptyDescription className="text-sm text-muted-foreground">
          {description}
        </EmptyDescription>
      </EmptyHeader>
      {action && <EmptyContent className="mt-1">{action}</EmptyContent>}
    </Empty>
  );
}
