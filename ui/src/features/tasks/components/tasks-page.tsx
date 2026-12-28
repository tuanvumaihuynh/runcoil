import { Link, useNavigate } from "@tanstack/react-router";
import { useMemo } from "react";

import { DataTable } from "@/components/data-table";
import { PageHeader } from "@/components/page-header";
import { Button } from "@/components/ui/button";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useNow } from "@/hooks/use-now";
import { NoWorkerSummary } from "@/features/tasks/components/no-worker-badge";
import { tasksColumns } from "@/features/tasks/components/tasks-columns";
import { useTasks } from "@/features/tasks/queries";

type TasksPageProps = {
  projectId: string;
  archived: boolean;
  onArchivedChange: (archived: boolean) => void;
};

export function TasksPage({ projectId, archived, onArchivedChange }: TasksPageProps) {
  const tasks = useTasks(projectId, { archived });
  const now = useNow();
  const navigate = useNavigate();

  const rows = useMemo(() => tasks.data?.pages.flatMap((page) => page.tasks) ?? [], [tasks.data]);
  const columns = useMemo(() => tasksColumns(projectId, now), [projectId, now]);
  const withoutWorker = rows.filter((task) => task.liveWorkerCount === 0).length;

  return (
    <div className="flex w-full flex-col gap-6">
      <PageHeader
        title="Tasks"
        description="Browse your Tasks, the functions your Workers register and run."
        describeInTooltip
        actions={!archived && withoutWorker > 0 && <NoWorkerSummary count={withoutWorker} />}
      />

      <ToggleGroup
        type="single"
        variant="outline"
        size="sm"
        aria-label="Show"
        value={archived ? "archived" : "active"}
        onValueChange={(next) => {
          if (next !== "") {
            onArchivedChange(next === "archived");
          }
        }}
      >
        <ToggleGroupItem value="active">Active</ToggleGroupItem>
        <ToggleGroupItem value="archived">Archived</ToggleGroupItem>
      </ToggleGroup>

      {tasks.isError && tasks.data === undefined ? (
        <div className="flex flex-col items-start gap-3">
          <p role="alert" className="text-sm text-destructive">
            Could not load tasks.
          </p>
          <Button variant="outline" onClick={() => void tasks.refetch()}>
            Try again
          </Button>
        </div>
      ) : (
        <DataTable
          columns={columns}
          data={rows}
          loading={tasks.isPending}
          compact
          onRowClick={(task) =>
            void navigate({
              to: "/projects/$projectId/tasks/$taskId",
              params: { projectId, taskId: task.id },
            })
          }
          emptyMessage={
            archived ? (
              "No archived Tasks. A Task you remove from your code moves here."
            ) : (
              <>
                A Task is a function your Worker registers with Runcoil. Start a Worker and its
                Tasks appear here.{" "}
                <Link
                  to="/projects/$projectId/runs"
                  params={{ projectId }}
                  className="text-foreground underline underline-offset-4"
                >
                  Get started
                </Link>
              </>
            )
          }
        />
      )}

      {tasks.hasNextPage && (
        <div>
          <Button
            variant="outline"
            onClick={() => void tasks.fetchNextPage()}
            disabled={tasks.isFetchingNextPage}
          >
            Load more
          </Button>
        </div>
      )}
    </div>
  );
}
