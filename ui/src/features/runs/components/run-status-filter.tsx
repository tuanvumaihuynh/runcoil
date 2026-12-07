import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { StatusDot } from "@/features/runs/components/run-status";
import { runStatusLabels, runStatusTones } from "@/features/runs/status";
import type { RunStatus } from "@/features/runs/status";
import { allStatuses, nextStatusFilter, statusFilterValue } from "@/features/runs/status-filter";

const order = ["failed", "running", "queued", "succeeded"] as const satisfies readonly RunStatus[];

type RunStatusFilterProps = {
  value: RunStatus[] | undefined;
  onChange: (value: RunStatus[] | undefined) => void;
};

export function RunStatusFilter({ value, onChange }: RunStatusFilterProps) {
  return (
    <ToggleGroup
      type="multiple"
      variant="outline"
      size="sm"
      className="flex-wrap"
      aria-label="Status"
      value={statusFilterValue(value)}
      onValueChange={(next) => onChange(nextStatusFilter(value, next))}
    >
      <ToggleGroupItem value={allStatuses}>All</ToggleGroupItem>
      {order.map((status) => (
        <ToggleGroupItem key={status} value={status}>
          <StatusDot tone={runStatusTones[status]} />
          {runStatusLabels[status]}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}
