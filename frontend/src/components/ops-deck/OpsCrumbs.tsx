// OpsCrumbs — a lane's "where does this belong" breadcrumb.
//
// It resolves each snapshot crumb to a real route (`/projects/$id` for the project,
// `/work-items/$id` below it) so the operator can jump straight from "something is
// running" to the thing it is running for. Deep chains collapse to `…` in the
// middle, keeping the project (the anchor) and the leaf (what is actually running),
// with the full path in the ellipsis's `title` so nothing is lost.
//
// Cards/crumbs are presentation only: this component holds no query and no timer.
import { Link } from "@tanstack/react-router";

import type { OpsCrumb } from "@/api/gen/orchicon/api/v1/workflow_service_pb";
import { cn } from "@/lib/utils";
import { collapseCrumbs, crumbTo, isEllipsis } from "./opsDeck";

export interface OpsCrumbsProps {
  crumbs: OpsCrumb[];
  /** How many segments to keep before collapsing (default 3). */
  max?: number;
  className?: string;
  /** Rendered instead of nothing when the snapshot sent no crumbs. */
  fallback?: React.ReactNode;
}

export function OpsCrumbs({ crumbs, max = 3, className, fallback }: OpsCrumbsProps) {
  if (crumbs.length === 0) return <>{fallback ?? null}</>;
  const segments = collapseCrumbs(crumbs, max);
  return (
    <nav aria-label="Breadcrumb" className={cn("flex min-w-0 items-center gap-1 text-xs", className)}>
      <ol className="flex min-w-0 items-center gap-1">
        {segments.map((seg, i) => (
          <li key={isEllipsis(seg) ? seg.key : seg.id} className="flex min-w-0 items-center gap-1">
            {i > 0 ? (
              <span aria-hidden="true" className="text-muted-foreground/60">
                ›
              </span>
            ) : null}
            {isEllipsis(seg) ? (
              <span
                title={seg.title}
                aria-label={`collapsed path: ${seg.title}`}
                className="px-0.5 text-muted-foreground"
                data-testid="ops-crumb-ellipsis"
              >
                …
              </span>
            ) : (
              <CrumbLink crumb={seg} isLeaf={i === segments.length - 1} />
            )}
          </li>
        ))}
      </ol>
    </nav>
  );
}

function CrumbLink({ crumb, isLeaf }: { crumb: OpsCrumb; isLeaf: boolean }) {
  const target = crumbTo(crumb);
  return (
    <Link
      to={target.to}
      params={target.params}
      title={crumb.title}
      data-testid={`ops-crumb-${crumb.kind}`}
      className={cn(
        "max-w-[14rem] truncate rounded px-0.5 underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring",
        isLeaf ? "text-foreground" : "text-muted-foreground hover:text-foreground",
      )}
    >
      {crumb.title}
    </Link>
  );
}
