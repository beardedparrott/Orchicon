// CreateAppStep — wizard step 1: create the Slack app (epic 9/11).
//
// With a CreateAppURL the operator gets the one-click "Create Slack app" button PLUS the
// pre-filled manifest. Without one (createAppUrl === ""), only Copy manifest shows, and the
// instructions switch to "Create New App → From a manifest".
import { useState } from "react";

import { useSlackManifest } from "@/api/messaging";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

export function CreateAppStep({
  onNext,
  readOnly = false,
}: {
  onNext: () => void;
  readOnly?: boolean;
}) {
  const { data, isLoading, error, refetch } = useSlackManifest();
  const [copied, setCopied] = useState(false);

  if (isLoading) {
    return (
      <div className="h-40 animate-pulse rounded-2xl bg-muted motion-reduce:animate-none" aria-label="Loading manifest" />
    );
  }
  if (error || !data) {
    return (
      <Card>
        <CardContent className="flex flex-col items-start gap-3 p-4 text-sm">
          <span className="text-destructive">Could not load the Slack manifest.</span>
          <Button variant="outline" size="sm" onClick={() => refetch()}>
            Retry
          </Button>
        </CardContent>
      </Card>
    );
  }

  const manifest = data.manifestJson ?? "";
  const createAppUrl = data.createAppUrl ?? "";
  const prettyManifest = (() => {
    try {
      return JSON.stringify(JSON.parse(manifest), null, 2);
    } catch {
      return manifest;
    }
  })();

  const copyManifest = async () => {
    try {
      await navigator.clipboard.writeText(manifest);
      setCopied(true);
      setTimeout(() => setCopied(false), 2_000);
    } catch {
      // Clipboard unavailable (permissions); the manifest is still shown in the block below.
    }
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle>Create the Slack app</CardTitle>
        <CardDescription>
          {createAppUrl
            ? "Create the app from the pre-filled manifest, then install it to your workspace."
            : "Create the app from a manifest you paste in Slack."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <ol className="list-decimal space-y-1 pl-5 text-sm text-muted-foreground">
          {createAppUrl ? (
            <>
              <li>Pick your workspace</li>
              <li>Create</li>
              <li>Install to workspace</li>
            </>
          ) : (
            <>
              <li>In Slack, open Create New App → From a manifest</li>
              <li>Paste the manifest below → Create</li>
              <li>Install to workspace</li>
            </>
          )}
        </ol>
        <div className="flex flex-wrap items-center gap-2">
          {createAppUrl ? (
            <Button asChild disabled={readOnly}>
              <a href={createAppUrl} target="_blank" rel="noopener noreferrer">
                Create Slack app
              </a>
            </Button>
          ) : null}
          <Button variant="outline" onClick={copyManifest}>
            {copied ? "Copied!" : "Copy manifest"}
          </Button>
        </div>
        <details className="rounded-xl border border-border">
          <summary className="cursor-pointer px-3 py-2 text-sm font-medium">Show manifest</summary>
          <pre className="max-h-64 overflow-auto px-3 pb-3 text-xs text-muted-foreground" data-testid="manifest-json">
            {prettyManifest}
          </pre>
        </details>
        <div className="flex justify-end">
          <Button onClick={onNext} disabled={readOnly}>
            Next
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}