import { Copy } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { shortId } from "@/lib/short-id";

export function IdChip({ id }: { id: string }) {
  async function copy() {
    try {
      await navigator.clipboard.writeText(id);
      toast.success("Copied");
    } catch {
      toast.error("Could not copy");
    }
  }

  return (
    <span
      title={id}
      className="inline-flex items-center gap-1 rounded-md bg-muted py-0.5 pr-0.5 pl-2 font-mono text-xs text-muted-foreground"
    >
      {shortId(id)}
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label="Copy the ID"
        onClick={() => void copy()}
        className="size-5"
      >
        <Copy />
      </Button>
    </span>
  );
}
