import type { ReactNode } from "react";

import { cn } from "@/lib/utils";

function Block({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <pre
      className={cn(
        "overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs whitespace-pre-wrap",
        className,
      )}
    >
      {children}
    </pre>
  );
}

export function JsonView({ value }: { value: unknown }) {
  return <Block>{JSON.stringify(value, null, 2)}</Block>;
}

export function TextView({ text, className }: { text: string; className?: string }) {
  return <Block className={className}>{text}</Block>;
}
