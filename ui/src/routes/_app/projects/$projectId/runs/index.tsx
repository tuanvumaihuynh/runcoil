import { createFileRoute } from "@tanstack/react-router";
import { z } from "zod";

import { RunsPage } from "@/features/runs/components/runs-page";
import { runStatuses } from "@/features/runs/status";

const runsSearchSchema = z.object({
  status: z.array(z.enum(runStatuses)).optional(),
  taskId: z.string().optional(),
});

export const Route = createFileRoute("/_app/projects/$projectId/runs/")({
  validateSearch: runsSearchSchema,
  component: RunsRoute,
});

function RunsRoute() {
  const { projectId } = Route.useParams();
  const { project } = Route.useRouteContext();
  const { status, taskId } = Route.useSearch();
  const navigate = Route.useNavigate();

  return (
    <RunsPage
      projectId={projectId}
      permissions={project.permissions}
      status={status}
      taskId={taskId}
      onFilterChange={(next) => void navigate({ search: next, replace: true })}
    />
  );
}
