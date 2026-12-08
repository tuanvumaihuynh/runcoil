import { useState } from "react";

import type { components } from "@/api/schema";
import { Fact, FactGrid } from "@/components/fact";
import { JsonView, TextView } from "@/components/json-view";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { StatusLabel } from "@/features/runs/components/run-status";
import { TriesChip } from "@/features/runs/components/run-steps";
import {
  offsetFrom,
  runOrigin,
  stepKindLabels,
  stepState,
  timeOfDay,
} from "@/features/runs/run-view";
import { delaysText, maxAttemptsText } from "@/features/tasks/retry-text";
import { formatDateTime, formatDuration } from "@/lib/format";
import { shortId } from "@/lib/short-id";

type Run = components["schemas"]["Run"];
type Step = components["schemas"]["Step"];

type Tab = "step" | "input" | "output" | "details";

type StepInspectorProps = {
  run: Run;
  step: Step | undefined;
};

export function StepInspector({ run, step }: StepInspectorProps) {
  const [tab, setTab] = useState<Tab>("step");
  // Without a Step there is no Step tab, so a choice made on it falls back to the input.
  const active = tab === "step" && step === undefined ? "input" : tab;
  const hasOutput = run.output !== undefined;
  const state = step === undefined ? undefined : stepState(run, step);

  return (
    <div className="flex flex-col">
      {step !== undefined && state !== undefined && (
        <div className="flex flex-col gap-4 border-b p-4">
          <div className="flex items-center justify-between gap-2">
            <h2 className="font-mono text-base font-medium break-all">{step.id}</h2>
            {step.kind === "do" && step.tryCount > 1 && <TriesChip step={step} />}
          </div>
          <FactGrid columns={2}>
            <Fact label="Status">
              <StatusLabel
                tone={state.tone}
                className={step.status === "failed" ? "text-status-failed" : undefined}
              >
                {state.label}
              </StatusLabel>
            </Fact>
            <Fact label="Recorded">
              +{formatDuration(offsetFrom(runOrigin(run), step.recordedAt))} (
              {timeOfDay(step.recordedAt)})
            </Fact>
            <Fact label="Kind">
              <span className="font-mono">{stepKindLabels[step.kind]}</span>
            </Fact>
          </FactGrid>
        </div>
      )}
      <Tabs value={active} onValueChange={(value) => setTab(value as Tab)} className="gap-0">
        <TabsList
          variant="line"
          className="h-10 w-full justify-start overflow-x-auto border-b px-3"
        >
          {step !== undefined && (
            <TabsTrigger value="step" className="flex-none">
              {step.status === "failed" ? "Error" : step.kind === "sleep" ? "Sleep" : "Output"}
            </TabsTrigger>
          )}
          <TabsTrigger value="input" className="flex-none">
            Run input
          </TabsTrigger>
          {hasOutput && (
            <TabsTrigger value="output" className="flex-none">
              Run output
            </TabsTrigger>
          )}
          <TabsTrigger value="details" className="flex-none">
            Run details
          </TabsTrigger>
        </TabsList>
        {step !== undefined && (
          <TabsContent value="step" className="p-4">
            <StepResult run={run} step={step} />
          </TabsContent>
        )}
        <TabsContent value="input" className="p-4">
          {run.input === undefined ? (
            <p className="text-sm text-muted-foreground">No input.</p>
          ) : (
            <JsonView value={run.input} />
          )}
        </TabsContent>
        {hasOutput && (
          <TabsContent value="output" className="p-4">
            <JsonView value={run.output} />
          </TabsContent>
        )}
        <TabsContent value="details" className="p-4">
          <RunDetails run={run} />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function StepResult({ run, step }: { run: Run; step: Step }) {
  if (step.error !== undefined) {
    return (
      <TextView
        text={`${step.error.code}: ${step.error.message}`}
        className="border border-status-failed/30 bg-status-failed-tint text-status-failed"
      />
    );
  }

  if (step.kind === "sleep" && step.wakeAt !== undefined) {
    const sleeping = run.waiting?.reason === "sleep" && run.waiting.stepId === step.id;
    return (
      <p className="text-sm">
        {sleeping ? "Wakes" : "Woke"} at {formatDateTime(step.wakeAt)}
      </p>
    );
  }

  if (step.status === "timed_out") {
    return <p className="text-sm text-status-warning">Timed out, no Event</p>;
  }

  if (step.kind === "send" && typeof step.output === "string") {
    return (
      <FactGrid columns={1}>
        <Fact label="Event ID">
          <span className="font-mono text-xs break-all">{step.output}</span>
        </Fact>
      </FactGrid>
    );
  }

  if (step.output === undefined) {
    return <p className="text-sm text-muted-foreground">No output.</p>;
  }

  return <JsonView value={step.output} />;
}

function RunDetails({ run }: { run: Run }) {
  const { retry } = run.config;

  return (
    <div className="flex flex-col gap-5">
      <FactGrid columns={2}>
        <Fact label="Run ID" className="col-span-2">
          <span className="font-mono text-xs break-all">{run.id}</span>
        </Fact>
        <Fact label="Created">{formatDateTime(run.createdAt)}</Fact>
        <Fact label="Started">
          {run.startedAt === undefined ? "Not started" : formatDateTime(run.startedAt)}
        </Fact>
        <Fact label="Ended">
          {run.endedAt === undefined ? "Not ended" : formatDateTime(run.endedAt)}
        </Fact>
        {run.attempt !== undefined && (
          <Fact label="Worker">
            <span title={run.attempt.workerId} className="font-mono text-xs">
              {shortId(run.attempt.workerId)}
            </span>
          </Fact>
        )}
      </FactGrid>
      <div className="flex flex-col gap-3">
        <h3 className="text-xs font-medium text-muted-foreground">Task default retry</h3>
        <FactGrid columns={2}>
          <Fact label="Max attempts">{maxAttemptsText(retry)}</Fact>
          <Fact label="Delays">{delaysText(retry)}</Fact>
        </FactGrid>
      </div>
    </div>
  );
}
