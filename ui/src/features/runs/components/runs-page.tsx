import { PageHeader } from "@/components/page-header";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { GetStarted } from "@/features/get-started/components/get-started";
import { RunStatusFilter } from "@/features/runs/components/run-status-filter";
import { RunsTable } from "@/features/runs/components/runs-table";
import { useRuns } from "@/features/runs/queries";
import type { RunStatus } from "@/features/runs/status";
import { useTask, useTasks } from "@/features/tasks/queries";
import type { Permission } from "@/lib/permissions";

const allTasks = "all";

type RunsPageProps = {
  projectId: string;
  permissions: readonly Permission[] | undefined;
  status: RunStatus[] | undefined;
  taskId: string | undefined;
  onFilterChange: (filter: { status?: RunStatus[]; taskId?: string }) => void;
};

export function RunsPage({
  projectId,
  permissions,
  status,
  taskId,
  onFilterChange,
}: RunsPageProps) {
  // The unfiltered list, shared with the table when no filter is set.
  const allRuns = useRuns(projectId, {});
  const noRuns = allRuns.data?.pages[0]?.runs.length === 0;
  const tasks = useTasks(projectId);
  const taskRows = tasks.data?.pages.flatMap((page) => page.tasks) ?? [];

  return (
    <div className="flex w-full flex-col gap-6">
      <PageHeader
        title="Runs"
        description="Track every Run, one execution of a Task, from the queue to its result."
        describeInTooltip
      />

      {noRuns ? (
        <GetStarted projectId={projectId} permissions={permissions} />
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <RunStatusFilter
              value={status}
              onChange={(next) => onFilterChange({ status: next, taskId })}
            />
            <Select
              value={taskId ?? allTasks}
              onValueChange={(next) =>
                onFilterChange({ status, taskId: next === allTasks ? undefined : next })
              }
            >
              <SelectTrigger size="sm" aria-label="Task" className="w-52">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={allTasks}>All Tasks</SelectItem>
                {taskRows.map((task) => (
                  <SelectItem key={task.id} value={task.id}>
                    {task.app} / {task.name}
                  </SelectItem>
                ))}
                {taskId !== undefined && !taskRows.some((task) => task.id === taskId) && (
                  <UnlistedTaskItem projectId={projectId} taskId={taskId} />
                )}
              </SelectContent>
            </Select>
          </div>
          <RunsTable projectId={projectId} filter={{ status, taskId }} />
        </>
      )}
    </div>
  );
}

// The chosen Task can be past the loaded pages of the Task list, so it is named from its own query.
function UnlistedTaskItem({ projectId, taskId }: { projectId: string; taskId: string }) {
  const { data: task } = useTask(projectId, taskId);

  return (
    <SelectItem value={taskId}>
      {task === undefined ? taskId : `${task.app} / ${task.name}`}
    </SelectItem>
  );
}
