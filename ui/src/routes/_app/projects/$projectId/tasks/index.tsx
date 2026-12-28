import { createFileRoute } from "@tanstack/react-router";
import { z } from "zod";

import { TasksPage } from "@/features/tasks/components/tasks-page";

const tasksSearchSchema = z.object({
  archived: z.boolean().optional(),
});

export const Route = createFileRoute("/_app/projects/$projectId/tasks/")({
  validateSearch: tasksSearchSchema,
  component: TasksRoute,
});

function TasksRoute() {
  const { projectId } = Route.useParams();
  const { archived = false } = Route.useSearch();
  const navigate = Route.useNavigate();

  return (
    <TasksPage
      projectId={projectId}
      archived={archived}
      onArchivedChange={(next) =>
        void navigate({ search: { archived: next || undefined }, replace: true })
      }
    />
  );
}
