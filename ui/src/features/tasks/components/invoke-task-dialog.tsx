import { zodResolver } from "@hookform/resolvers/zod";
import { useNavigate } from "@tanstack/react-router";
import { Play, TriangleAlert } from "lucide-react";
import { useState, type KeyboardEvent } from "react";
import { Controller, useForm } from "react-hook-form";
import { toast } from "sonner";

import type { components } from "@/api/schema";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Textarea } from "@/components/ui/textarea";
import { invokeBody, invokeTaskSchema, type InvokeTaskValues } from "@/features/tasks/invoke-input";
import { useInvokeTask } from "@/features/tasks/queries";
import { dismissGuard, scrollableDialogClass } from "@/lib/dialog";
import { setServerErrors } from "@/lib/form-errors";

type Task = components["schemas"]["Task"];

const defaultValues: InvokeTaskValues = { input: "" };

type InvokeTaskDialogProps = {
  projectId: string;
  task: Task;
};

export function InvokeTaskDialog({ projectId, task }: InvokeTaskDialogProps) {
  const [open, setOpen] = useState(false);
  // Made when the dialog opens and kept while it stays open, so a double click or a retry after a
  // network error starts one Run.
  const [idempotencyKey, setIdempotencyKey] = useState("");
  const invokeTask = useInvokeTask();
  const navigate = useNavigate();

  const form = useForm<InvokeTaskValues>({
    resolver: zodResolver(invokeTaskSchema),
    defaultValues,
  });

  function close() {
    setOpen(false);
    invokeTask.reset();
    form.reset(defaultValues);
  }

  function handleOpenChange(next: boolean) {
    if (next) {
      setIdempotencyKey(crypto.randomUUID());
      setOpen(true);
    } else if (!invokeTask.isPending) {
      close();
    }
  }

  function onSubmit({ input }: InvokeTaskValues) {
    if (invokeTask.isPending) {
      return;
    }

    invokeTask.mutate(
      {
        params: { path: { projectId, taskId: task.id } },
        body: { idempotencyKey },
        bodySerializer: () => invokeBody(input, idempotencyKey),
      },
      {
        onSuccess: ({ runId }) => {
          close();
          toast.success("Run started");
          void navigate({ to: "/projects/$projectId/runs/$runId", params: { projectId, runId } });
        },
        onError: (error) =>
          setServerErrors(form.setError, error, ["input"], "Could not start the Run. Try again."),
      },
    );
  }

  function submitOnModEnter(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) {
      event.preventDefault();
      event.currentTarget.form?.requestSubmit();
    }
  }

  const rootError = form.formState.errors.root;

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogTrigger asChild>
        <Button size="sm">
          <Play />
          Invoke
        </Button>
      </DialogTrigger>
      <DialogContent className={scrollableDialogClass} {...dismissGuard(invokeTask.isPending)}>
        <form onSubmit={form.handleSubmit(onSubmit)} noValidate>
          <DialogHeader>
            <DialogTitle>
              Invoke <span className="text-muted-foreground">{task.app} / </span>
              {task.name}
            </DialogTitle>
            <DialogDescription>Starts a Run of this Task now.</DialogDescription>
          </DialogHeader>
          <FieldGroup className="py-4">
            <Controller
              name="input"
              control={form.control}
              render={({ field, fieldState }) => (
                <Field data-invalid={fieldState.invalid}>
                  <FieldLabel htmlFor={field.name}>Input</FieldLabel>
                  <Textarea
                    {...field}
                    id={field.name}
                    rows={8}
                    className="field-sizing-fixed font-mono"
                    placeholder='{"orderId": 42}'
                    spellCheck={false}
                    autoCapitalize="off"
                    autoComplete="off"
                    aria-invalid={fieldState.invalid}
                    onKeyDown={submitOnModEnter}
                  />
                  <FieldDescription>JSON. Leave empty for no input.</FieldDescription>
                  {fieldState.invalid && <FieldError errors={[fieldState.error]} />}
                </Field>
              )}
            />
            {rootError?.message !== undefined && (
              <Alert variant="destructive">
                <AlertDescription>{rootError.message}</AlertDescription>
              </Alert>
            )}
          </FieldGroup>
          {task.workers.length === 0 && (
            <Alert
              role="note"
              className="mb-4 border-status-warning-border bg-status-warning-tint text-status-warning *:data-[slot=alert-description]:text-status-warning"
            >
              <TriangleAlert />
              <AlertDescription>
                No live Worker serves this Task. The Run waits in the queue until one connects.
              </AlertDescription>
            </Alert>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={invokeTask.isPending}
              onClick={() => handleOpenChange(false)}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={invokeTask.isPending}>
              {invokeTask.isPending ? "Invoking…" : "Invoke"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
