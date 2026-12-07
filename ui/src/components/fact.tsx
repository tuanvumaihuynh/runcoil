import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

type FactGridProps = {
  columns?: 1 | 2 | 3;
  children: ReactNode;
  className?: string;
};

const columnClasses = { 1: "grid-cols-1", 2: "grid-cols-2", 3: "grid-cols-3" } as const;

export function FactGrid({ columns = 2, children, className }: FactGridProps) {
  return (
    <dl className={cn("grid gap-x-4 gap-y-3", columnClasses[columns], className)}>{children}</dl>
  );
}

type FactProps = {
  label: string;
  children: ReactNode;
  className?: string;
};

export function Fact({ label, children, className }: FactProps) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-0.5", className)}>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="text-sm font-medium break-words">{children}</dd>
    </div>
  );
}
