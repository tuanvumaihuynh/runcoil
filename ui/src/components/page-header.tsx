import type { ReactNode } from "react";

import { HelpTip } from "@/components/help-tip";

type PageHeaderProps = {
  title: ReactNode;
  description?: string;
  /** Moves the description into a `?` tooltip beside the title. */
  describeInTooltip?: boolean;
  /** Shown before the title, such as a status. */
  leading?: ReactNode;
  /** Shown beside the title, such as an ID. */
  trailing?: ReactNode;
  /** A line under the title. */
  meta?: ReactNode;
  actions?: ReactNode;
};

export function PageHeader({
  title,
  description,
  describeInTooltip = false,
  leading,
  trailing,
  meta,
  actions,
}: PageHeaderProps) {
  return (
    <div className="flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 flex-col gap-1">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {leading}
          <h1 className="text-2xl font-normal">{title}</h1>
          {description && describeInTooltip && (
            <HelpTip label="About this page">{description}</HelpTip>
          )}
          {trailing}
        </div>
        {description && !describeInTooltip && (
          <p className="text-sm text-muted-foreground">{description}</p>
        )}
        {meta}
      </div>
      {actions && (
        <div
          className={
            describeInTooltip
              ? "flex min-h-8 shrink-0 flex-wrap items-center gap-2"
              : "flex shrink-0 flex-wrap gap-2"
          }
        >
          {actions}
        </div>
      )}
    </div>
  );
}
