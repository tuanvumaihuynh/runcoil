import { CircleQuestionMark } from "lucide-react";
import type { ReactNode } from "react";

import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";

type HelpTipProps = {
  /** Names the button for a screen reader. */
  label: string;
  children: ReactNode;
};

export function HelpTip({ label, children }: HelpTipProps) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button variant="ghost" size="icon-xs" aria-label={label} className="text-muted-foreground">
          <CircleQuestionMark />
        </Button>
      </TooltipTrigger>
      <TooltipContent className="max-w-72" style={{ animation: "none" }}>
        {children}
      </TooltipContent>
    </Tooltip>
  );
}
