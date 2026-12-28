import { Link } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useState } from "react";

import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import {
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuSub,
  SidebarMenuSubButton,
  SidebarMenuSubItem,
} from "@/components/ui/sidebar";
import { isAppOpen, readAppChoices, storeAppChoices } from "@/features/tasks/app-tree";
import { useApps } from "@/features/tasks/queries";

export function AppTaskTree({
  projectId,
  currentTaskId,
  closedOnTaskId,
  onCloseCurrentApp,
  onNavigate,
}: {
  projectId: string;
  currentTaskId: string | undefined;
  // The Task on whose page the user closed its App. The caller keeps it, because the phone
  // sheet unmounts the tree.
  closedOnTaskId: string | undefined;
  onCloseCurrentApp: (taskId: string) => void;
  onNavigate: () => void;
}) {
  const { data } = useApps(projectId);
  const [choices, setChoices] = useState(() => readAppChoices(projectId));

  if (!data || data.apps.length === 0) {
    return null;
  }

  const projectTaskCount = data.apps.reduce((count, app) => count + app.tasks.length, 0);

  return (
    <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto px-2 py-1 group-data-[collapsible=icon]:hidden">
      <SidebarMenu className="pl-3.5">
        {data.apps.map((app) => {
          const holdsCurrent = app.tasks.some((task) => task.id === currentTaskId);
          const open = isAppOpen({
            choice: choices.get(app.name),
            projectTaskCount,
            revealed: holdsCurrent && closedOnTaskId !== currentTaskId,
          });
          const setOpen = (next: boolean) => {
            const updated = new Map(choices).set(app.name, next);
            setChoices(updated);
            storeAppChoices(projectId, updated);
            if (!next && holdsCurrent && currentTaskId !== undefined) {
              onCloseCurrentApp(currentTaskId);
            }
          };

          return (
            <Collapsible key={app.name} asChild open={open} onOpenChange={setOpen}>
              <SidebarMenuItem>
                <SidebarMenuSubButton asChild className="w-full [&[data-state=open]>svg]:rotate-90">
                  <CollapsibleTrigger title={app.name}>
                    <ChevronRight />
                    <span>{app.name}</span>
                  </CollapsibleTrigger>
                </SidebarMenuSubButton>
                <CollapsibleContent>
                  <SidebarMenuSub className="mr-0 pr-0">
                    {app.tasks.map((task) => (
                      <SidebarMenuSubItem key={task.id}>
                        <SidebarMenuSubButton asChild isActive={task.id === currentTaskId}>
                          <Link
                            to="/projects/$projectId/tasks/$taskId"
                            params={{ projectId, taskId: task.id }}
                            title={task.name}
                            onClick={onNavigate}
                          >
                            <span>{task.name}</span>
                          </Link>
                        </SidebarMenuSubButton>
                      </SidebarMenuSubItem>
                    ))}
                  </SidebarMenuSub>
                </CollapsibleContent>
              </SidebarMenuItem>
            </Collapsible>
          );
        })}
      </SidebarMenu>
    </div>
  );
}
