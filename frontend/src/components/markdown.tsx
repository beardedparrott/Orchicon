import { Children, cloneElement, isValidElement, memo, useMemo } from "react";
import type {
  AnchorHTMLAttributes,
  ButtonHTMLAttributes,
  ImgHTMLAttributes,
  MouseEvent as ReactMouseEvent,
  ReactElement,
  ReactNode,
} from "react";
import ReactMarkdown from "react-markdown";
import remarkEmoji from "remark-emoji";
import remarkGfm from "remark-gfm";
import type { Components } from "react-markdown";

import { SearchHighlight } from "@/components/chat/SearchHighlight";
import {
  makeMediaUrlTransform,
  MediaImage,
  isSafeMediaSrc,
  mediaUrlTransform,
  type DesignerMedia,
} from "@/components/chat/media";
import {
  useMarkdownProject,
  type MarkdownProjectValue,
} from "@/components/markdownProjectContext";
import {
  isInlineImagePath,
  isSpaRoute,
  linkTarget,
  projectPathFromMediaUrl,
  resolveAbsoluteLink,
  resolveArtifactLink,
  resolveProjectLink,
} from "@/lib/projectLinks";
import { remarkHardBreaks } from "@/lib/remarkHardBreaks";
import { cn } from "@/lib/utils";

// markChildren wraps every TEXT RUN inside a block element in SearchHighlight, so an in-transcript search
// can mark the hits where they actually are.
//
// WHY IT RECURSES rather than marking only direct string children: react-markdown hands a paragraph
// ["plain ", <strong>["bold"]</strong>, " tail"] as children, and a match inside the emphasis is exactly
// as findable as one outside it. Marking only the top level would leave hits inside bold/link/code
// unmarked and make the highlight look patchy for no reason the operator could see.
//
// IT CLONES HOST ELEMENTS ONLY IN SO FAR AS IT MUST — `{...el.props, children: …}` — so an element's own
// attributes, className and handler identity are untouched. Nothing here runs when no search is active:
// componentsFor returns the plain COMPONENTS object outright, so the default render path cannot regress.
function markChildren(children: ReactNode, query: string): ReactNode {
  return Children.map(children, (child) => {
    if (typeof child === "string") {
      return <SearchHighlight text={child} query={query} />;
    }
    if (isValidElement(child)) {
      const el = child as ReactElement<{ children?: ReactNode }>;
      if (el.props && "children" in el.props) {
        return cloneElement(el, {
          ...el.props,
          children: markChildren(el.props.children, query),
        } as Partial<{ children?: ReactNode }>);
      }
    }
    return child;
  });
}

/**
 * MarkdownImageProps is the img renderer's prop shape: every intrinsic <img> attribute react-markdown
 * passes (src, alt, title, width, height) plus this feature's one addition.
 */
export interface MarkdownImageProps extends ImgHTMLAttributes<HTMLImageElement> {
  /** Fired when the operator asks to edit the image. Undefined leaves the lightbox's default
   *  OPEN_IN_DESIGNER_EVENT behaviour in place, which `useDesignerAutoOpen` listens for. */
  onOpenInDesigner?: (m: DesignerMedia) => void;
  /**
   * The bound project, when this document came from a page that has one. It lets a src the model
   * WROTE (`monster.jpg`, `file:///proj/art/hero.png`) resolve to the project's media route instead
   * of being refused, and it makes "Open in Designer" open the PROJECT file — so the Designer's Save
   * writes back to the real path instead of creating a new one.
   */
  project?: MarkdownProjectValue | null;
}

/**
 * projectPathForSrc — the project-relative path an <img src> refers to, or null.
 *
 * By the time this renderer runs, urlTransform has ALREADY rewritten a resolvable project src into
 * `/api/v1/projects/{id}/media?path=…`, so the common case is reading the path back out of our own
 * URL. The second branch is for a src that arrived unresolved (no project id, but a project dir):
 * it resolves to a path that simply cannot be drawn, and the caller renders the refusal.
 */
function projectPathForSrc(
  src: string | undefined,
  project: MarkdownProjectValue | null | undefined,
): string | null {
  if (!src) return null;
  const fromMediaUrl = projectPathFromMediaUrl(src);
  if (fromMediaUrl) return fromMediaUrl;
  const link = project ? resolveProjectLink(src, project.projectDir) : null;
  return link && isInlineImagePath(link.path) ? link.path : null;
}

/**
 * MarkdownImage is COMPONENTS.img: the ONLY renderer for an image in assistant prose.
 *
 * IT DOES NOT TRUST `src`. react-markdown's urlTransform (mediaUrlTransform) already blanks a
 * rejected URL, but this renderer checks isSafeMediaSrc itself and, on failure, renders the alt text
 * and nothing else. Two checks because they fail differently: the transform runs on EVERY url
 * attribute in the document and cannot know which element it is decorating, while this check knows it
 * is an image and can therefore show a legible fallback instead of a broken-image icon.
 *
 * A rejected src is a real case, not a hypothetical: the transcript carries text a model wrote, and a
 * model that has been told to inline screenshots will produce `![x](javascript:…)`, `![x](foo.png)`
 * or a `data:text/html` URI. The renderer's job is to draw nothing rather than to fetch something.
 */
export function MarkdownImage({ src, alt, onOpenInDesigner, project, ...rest }: MarkdownImageProps) {
  // A src that urlTransform already rewrote into the project media route is safe to draw; what the
  // project adds is the ACTION. Opening the PROJECT path (not a blob URL) is what makes the
  // Designer's Save write back to the real file instead of inventing a new one.
  const projectPath = projectPathForSrc(src, project);
  if (!isSafeMediaSrc(src)) {
    return (
      <span className="text-xs text-muted-foreground" data-testid="markdown-img-refused">
        [image not rendered: {alt || "unknown"}]
      </span>
    );
  }
  const openProjectFile = projectPath
    ? () => {
        // The lightbox hands us a DesignerMedia; the project wants a PATH.
        project!.onOpenInDesigner(projectPath);
      }
    : undefined;
  return (
    <MediaImage
      src={src}
      alt={alt ?? ""}
      name={rest.title ?? alt}
      onOpenInDesigner={onOpenInDesigner ?? openProjectFile}
      className="my-1"
    />
  );
}

const LINK_CLASS = "text-primary underline underline-offset-2 hover:text-primary/80";

/**
 * MarkdownLinkProps is the `a` renderer's prop shape, plus the bound project.
 */
export interface MarkdownLinkProps extends AnchorHTMLAttributes<HTMLAnchorElement> {
  project?: MarkdownProjectValue | null;
}

/**
 * MarkdownLink is COMPONENTS.a on a page with a project bound.
 *
 * THE RULE IT ENFORCES: a link to a file in the operator's project is an ACTION, not a URL. A
 * `file://…` href handed to a browser is either blocked outright or leaks the operator's directory
 * layout into a tab that cannot open it, and a relative href resolves against the SPA's route —
 * `[see src/main.ts](src/main.ts)` in a chat becomes a navigation to `/ask-orchicon/src/main.ts`,
 * which is a 404 that looks like a bug in the transcript. So a resolvable project link renders as a
 * BUTTON that opens the file in the right pane, and nothing here ever emits `href="file://…"`.
 *
 * WHAT STAYS A REAL ANCHOR: an https/mailto URL (a genuine off-site link, opened in a new tab with
 * the usual rel), an in-app SPA route (`/work-items/123`, which the router owns), and a bare
 * `#fragment`.
 *
 * WHAT BECOMES PLAIN TEXT: a `file://` URL that names a file OUTSIDE projectDir, or anything
 * unresolvable. Drawing it as a link would promise an action the client cannot perform, so it renders
 * as inert text carrying the same label.
 */
export function MarkdownLink({ href, children, className, project, onClick, ...rest }: MarkdownLinkProps) {
  const raw = typeof href === "string" ? href.trim() : "";
  const hasScheme = /^[a-z][a-z0-9+.-]*:/i.test(raw);
  const isFile = /^file:/i.test(raw);

  // No project bound: fall back to the ordinary anchor, but never let a `file://` href through.
  if (!project) {
    if (raw === "" || isFile) {
      return (
        <span
          className={cn("text-muted-foreground", className)}
          data-testid="markdown-file-link-unavailable"
          title={raw || undefined}
        >
          {children}
        </span>
      );
    }
    return (
      <a
        className={cn(LINK_CLASS, className)}
        href={href}
        target={hasScheme ? "_blank" : undefined}
        rel="noopener noreferrer"
        {...rest}
      >
        {children}
      </a>
    );
  }

  // A CONVERSATION ARTIFACT markdown link opens the Designer, served through the conversation
  // artifact endpoint — it is checked BEFORE the SPA-route branch below, because an absolute path
  // like `/tmp/orchicon-ask/<conv>/plan.md` is OUTSIDE projectDir and would otherwise fall through
  // to that branch and render as an in-app anchor. resolveArtifactLink refuses any path inside
  // projectDir (that is a PROJECT link, handled below), any non-markdown extension, any `..`, and
  // any relative path, so the two branches are disjoint by construction. Only when the page supplies
  // onOpenArtifact does this branch exist; otherwise artifact links stay inert text as before.
  // AN ABSOLUTE HOST PATH THAT IS NEITHER A PROJECT FILE NOR AN ARTIFACT comes first.
  //
  // WHY BEFORE THE ARTIFACT BRANCH: agent output does not land in a conversation's artifact
  // directory. Antigravity writes its plans to ~/.gemini/antigravity-cli/brain/<id>/*.md,
  // which the artifact endpoint can never serve — its containment is the Ask dir — so that
  // branch produced a 404 on a file that plainly exists. resolveAbsoluteLink refuses anything
  // under projectDir, so a project file still goes through the project branch below and the
  // three cases stay disjoint.
  const absolute = project.onOpenAbsolute
    ? resolveAbsoluteLink(raw, project.projectDir)
    : null;
  if (absolute) {
    return (
      <button
        {...(rest as unknown as ButtonHTMLAttributes<HTMLButtonElement>)}
        className={cn(LINK_CLASS, "cursor-pointer bg-transparent p-0 text-left", className)}
        data-testid="markdown-absolute-link"
        data-path={absolute}
        title={`Open ${absolute} in Designer`}
        type="button"
        onClick={(e) => {
          onClick?.(e as unknown as ReactMouseEvent<HTMLAnchorElement>);
          project.onOpenAbsolute!(absolute);
        }}
      >
        {children}
      </button>
    );
  }

  const artifact = project.onOpenArtifact ? resolveArtifactLink(raw, project.projectDir) : null;
  if (artifact) {
    return (
      <button
        // Same wide-cast + re-set type/onClick pattern as the project-link button below: react-markdown
        // hands an ANCHOR renderer its props, and a BUTTON with no type submits inside a form.
        {...(rest as unknown as ButtonHTMLAttributes<HTMLButtonElement>)}
        className={cn(LINK_CLASS, "cursor-pointer bg-transparent p-0 text-left", className)}
        data-testid="markdown-artifact-link"
        data-path={artifact}
        title={`Open ${artifact} in Designer`}
        type="button"
        onClick={(e) => {
          onClick?.(e as unknown as ReactMouseEvent<HTMLAnchorElement>);
          project.onOpenArtifact!(artifact);
        }}
      >
        {children}
      </button>
    );
  }

  // An off-site URL, a SPA route or a bare fragment is not a file — the router or the browser owns
  // it. The SPA route has to be tested HERE, before resolveProjectLink: an absolute path outside
  // projectDir is refused by that resolver (correctly, it is containment), and without this check
  // `/work-items/123` would come back null and render as inert text instead of a route.
  const rootDir = project.projectDir.replace(/\/+$/, "");
  const underProjectDir = rootDir !== "" && raw.startsWith(`${rootDir}/`);
  if ((hasScheme && !isFile) || raw.startsWith("#") || (isSpaRoute(raw) && !underProjectDir)) {
    return (
      <a
        className={cn(LINK_CLASS, className)}
        href={href}
        // Only an off-site SCHEME opens a new tab. A route in this app keeps the operator here,
        // and a fragment is in-page — both would lose SPA state for nothing.
        target={hasScheme ? "_blank" : undefined}
        rel="noopener noreferrer"
        {...rest}
      >
        {children}
      </a>
    );
  }

  const link = resolveProjectLink(raw, project.projectDir);
  if (!link) {
    return (
      <span
        className={cn("text-muted-foreground", className)}
        data-testid="markdown-file-link-unavailable"
        title={raw || undefined}
      >
        {children}
      </span>
    );
  }

  const target = linkTarget(link.path);
  const where = target === "designer" ? "Designer" : "File View";
  const rangeLabel = link.range ? ` lines ${link.range.start}-${link.range.end}` : "";
  return (
    <button
      // react-markdown hands this renderer ANCHOR props, and an anchor's handlers/`type` do not
      // line up with a button's (HTMLAnchorElement lacks `disabled`, `form`, …; its `type` is a free
      // string). The cast is deliberately wide and `type`/`onClick` are re-set afterwards, which is
      // the whole reason the spread comes first: a BUTTON with no type submits inside a form, and an
      // anchor-supplied onClick must still run before the in-app action.
      {...(rest as unknown as ButtonHTMLAttributes<HTMLButtonElement>)}
      className={cn(LINK_CLASS, "cursor-pointer bg-transparent p-0 text-left", className)}
      data-testid="markdown-file-link"
      data-path={link.path}
      data-target={target}
      title={`Open ${link.path}${rangeLabel} in ${where}`}
      type="button"
      onClick={(e) => {
        onClick?.(e as unknown as ReactMouseEvent<HTMLAnchorElement>);
        if (target === "designer") project.onOpenInDesigner(link.path);
        else project.onOpenFile(link.path, link.range);
      }}
    >
      {children}
    </button>
  );
}

/**
 * componentsFor returns the renderer set, with text runs marked when a search query is active and the
 * img renderer carrying the caller's "Open in Designer" callback when it has one.
 *
 * IT SHORT-CIRCUITS TO THE SHARED OBJECT when there is nothing to override, so the overwhelmingly
 * common case (no search, no Designer callback) hands react-markdown a STABLE reference and a memo
 * that re-renders for a highlight change still cannot rebuild the tree.
 */
function componentsFor(
  query: string,
  onOpenInDesigner?: MarkdownImageProps["onOpenInDesigner"],
  project?: MarkdownProjectValue | null,
): Components {
  const q = query.trim();
  if (q === "" && !onOpenInDesigner && !project) return COMPONENTS;
  const mark = (children: ReactNode) => markChildren(children, q);
  return {
    ...COMPONENTS,
    img: (props) => <MarkdownImage {...props} onOpenInDesigner={onOpenInDesigner} project={project} />,
    a: (props) => <MarkdownLink {...props} project={project} />,
    // Every element that can HOLD prose. Inline spans (strong/em/a/code) are handled by the recursion
    // above, so only the containers need an entry.
    h1: ({ className, children, ...props }) => (
      <h1 className={cn("mb-3 mt-5 text-xl font-bold first:mt-0", className)} {...props}>{mark(children)}</h1>
    ),
    h2: ({ className, children, ...props }) => (
      <h2 className={cn("mb-2 mt-4 text-lg font-semibold", className)} {...props}>{mark(children)}</h2>
    ),
    h3: ({ className, children, ...props }) => (
      <h3 className={cn("mb-1.5 mt-3 text-base font-medium", className)} {...props}>{mark(children)}</h3>
    ),
    p: ({ className, children, ...props }) => (
      <p className={cn("mb-2 last:mb-0", className)} {...props}>{mark(children)}</p>
    ),
    li: ({ className, children, ...props }) => (
      <li className={cn("mb-0.5", className)} {...props}>{mark(children)}</li>
    ),
    th: ({ className, children, ...props }) => (
      <th className={cn("border-b px-2 py-1 font-medium text-muted-foreground", className)} {...props}>{mark(children)}</th>
    ),
    td: ({ className, children, ...props }) => (
      <td className={cn("border-b px-2 py-1", className)} {...props}>{mark(children)}</td>
    ),
    blockquote: ({ className, children, ...props }) => (
      <blockquote
        className={cn("mb-2 border-l-2 border-muted-foreground/30 pl-3 italic text-muted-foreground last:mb-0", className)}
        {...props}
      >{mark(children)}</blockquote>
    ),
  };
}

const COMPONENTS: Components = {
  h1: ({ className, ...props }) => (
    <h1 className={cn("mb-3 mt-5 text-xl font-bold first:mt-0", className)} {...props} />
  ),
  h2: ({ className, ...props }) => (
    <h2 className={cn("mb-2 mt-4 text-lg font-semibold", className)} {...props} />
  ),
  h3: ({ className, ...props }) => (
    <h3 className={cn("mb-1.5 mt-3 text-base font-medium", className)} {...props} />
  ),
  p: ({ className, ...props }) => (
    <p className={cn("mb-2 last:mb-0", className)} {...props} />
  ),
  ul: ({ className, ...props }) => (
    <ul className={cn("mb-2 list-disc pl-5 last:mb-0", className)} {...props} />
  ),
  ol: ({ className, ...props }) => (
    <ol className={cn("mb-2 list-decimal pl-5 last:mb-0", className)} {...props} />
  ),
  li: ({ className, ...props }) => (
    <li className={cn("mb-0.5", className)} {...props} />
  ),
  code: ({ className, children, ...props }) => {
    const isInline = !className;
    if (isInline) {
      return (
        <code
          className="rounded px-1 py-0.5 font-mono text-xs [background:color-mix(in_srgb,currentColor_12%,transparent)]"
          {...props}
        >
          {children}
        </code>
      );
    }
    return (
      <pre className="mb-2 overflow-x-auto rounded-md p-3 last:mb-0 [background:color-mix(in_srgb,currentColor_10%,transparent)]">
        <code className={cn("font-mono text-xs leading-relaxed", className)} {...props}>
          {children}
        </code>
      </pre>
    );
  },
  pre: ({ children }) => <>{children}</>,
  blockquote: ({ className, ...props }) => (
    <blockquote
      className={cn("mb-2 border-l-2 border-muted-foreground/30 pl-3 italic text-muted-foreground last:mb-0", className)}
      {...props}
    />
  ),
  table: ({ className, ...props }) => (
    <div className="mb-2 overflow-x-auto last:mb-0">
      <table className={cn("w-full text-left text-sm", className)} {...props} />
    </div>
  ),
  th: ({ className, ...props }) => (
    <th className={cn("border-b px-2 py-1 font-medium text-muted-foreground", className)} {...props} />
  ),
  td: ({ className, ...props }) => (
    <td className={cn("border-b px-2 py-1", className)} {...props} />
  ),
  // THE a RENDERER, for pages with no project bound. It keeps the shared link styling but decides the
  // target from the href: a `file://` URL or an empty one (which is what defaultUrlTransform leaves
  // behind for a relative or file: href) is NOT a navigable link — an <a href=""> navigates to the
  // current route, which reads as "the link did nothing useful" — so it renders as inert text.
  a: ({ href, children, className, ...props }) => {
    const raw = typeof href === "string" ? href.trim() : "";
    if (raw === "" || /^file:/i.test(raw)) {
      return (
        <span
          className={cn("text-muted-foreground", className)}
          data-testid="markdown-file-link-unavailable"
          title={raw || undefined}
        >
          {children}
        </span>
      );
    }
    const inApp = isSpaRoute(raw);
    return (
      <a
        className={cn(LINK_CLASS, className)}
        href={href}
        target={inApp ? undefined : "_blank"}
        rel="noopener noreferrer"
        {...props}
      >
        {children}
      </a>
    );
  },
  hr: ({ className, ...props }) => (
    <hr className={cn("my-3 border-muted-foreground/20", className)} {...props} />
  ),
  // THE img RENDERER. react-markdown's default draws every <img> it is handed, which is exactly the
  // behaviour this feature exists to remove: a `javascript:` or `data:text/html` src that the model
  // emitted must never become a fetch. MarkdownImage refuses those and shows the alt text instead.
  img: (props) => <MarkdownImage {...props} />,
};

// Module-level plugin arrays so ReactMarkdown never sees a fresh array reference on re-render.
const REMARK_PLUGINS = [remarkGfm, remarkEmoji];
const REMARK_PLUGINS_PRESERVE_BREAKS = [remarkGfm, remarkEmoji, remarkHardBreaks];

// NOTE ON `prose-custom`, which used to be on the wrapper div: it was DEAD. Introduced with this
// component and never defined — not in src/index.css (checked across the whole tree, and absent
// from the built stylesheet too), and `@tailwindcss/typography`, whose `prose` modifiers the name
// imitates, is not a dependency. It styled nothing. It also was not needed: the wrapper sets the
// text utilities it actually wants (text-sm / leading-relaxed / the wrapping rule) and every
// element is styled explicitly through COMPONENTS below, so dropping the class changes no pixel.
export const Markdown = memo(function Markdown({
  children,
  className,
  preserveBreaks = false,
  highlight = "",
  onOpenInDesigner,
  projectId,
  projectDir,
}: {
  children?: string | null;
  className?: string;
  /**
   * preserveBreaks keeps a newline the author TYPED as a line break, instead of letting CommonMark collapse it
   * to a space.
   *
   * IT IS OPT-IN, AND THAT IS THE WHOLE POINT. CommonMark's soft break is correct for prose the model wrote —
   * that text is machine-wrapped and joining its lines is what lets it reflow to any width. It is wrong for
   * text a person typed by hand, where the line they broke is a line they meant (see remarkHardBreaks.ts). Only
   * the user-authored surfaces pass it, so enabling it here cannot reflow the assistant's answers, the system
   * prompt panel, reasoning, or any stored description that happens to be rendered through this component.
   */
  preserveBreaks?: boolean;
  /**
   * highlight is the ACTIVE in-transcript search query. Every occurrence inside this text is wrapped in
   * <mark>, so the operator can see WHERE the match is rather than only that the message contains one.
   * Empty (the default) renders exactly as before — see componentsFor.
   */
  highlight?: string;
  /**
   * onOpenInDesigner is passed to the img renderer, so an inline image in prose offers the same
   * "Open in Designer" action an attachment tile does. UNDEFINED BY DEFAULT, and that is deliberate:
   * the Designer tab is Task 2.2, so today the callback fires OPEN_IN_DESIGNER_EVENT and nothing is
   * listening yet (chat/media.tsx). A page that wants a different seam passes its own.
   */
  onOpenInDesigner?: MarkdownImageProps["onOpenInDesigner"];
  /**
   * projectId / projectDir OVERRIDE the values from MarkdownProjectContext, for a page that needs a
   * project different from the one it wrapped itself in. Both are optional: with neither a context nor
   * props, this component behaves exactly as it always has.
   */
  projectId?: string;
  projectDir?: string;
}) {
  const contextProject = useMarkdownProject();
  // Props win over context field by field, so a caller can override the id while keeping the
  // context's callbacks (and vice versa). Null when there is nothing to override with.
  const project = useMemo<MarkdownProjectValue | null>(() => {
    const id = projectId ?? contextProject?.projectId ?? "";
    const dir = projectDir ?? contextProject?.projectDir ?? "";
    if (!contextProject && id === "") return null;
    if (!id) return null;
    const base = contextProject ?? { projectId: id, projectDir: dir, onOpenFile: () => {}, onOpenInDesigner: () => {} };
    return { ...base, projectId: id, projectDir: dir };
  }, [projectId, projectDir, contextProject]);

  const components = useMemo(
    () => componentsFor(highlight, onOpenInDesigner, project),
    [highlight, onOpenInDesigner, project],
  );
  const urlTransform = useMemo(
    () => (project ? makeMediaUrlTransform(project) : mediaUrlTransform),
    [project],
  );
  if (!children) return null;
  const remarkPlugins = preserveBreaks
    ? REMARK_PLUGINS_PRESERVE_BREAKS
    : REMARK_PLUGINS;
  return (
    <div className={cn("text-sm leading-relaxed break-words [overflow-wrap:anywhere]", className)}>
      {/* urlTransform is what makes a `data:image/…` src survive react-markdown's URL sanitiser —
          without it the data-URI half of the allow-list is dead code (see chat/media.tsx). */}
      <ReactMarkdown
        components={components}
        remarkPlugins={remarkPlugins}
        urlTransform={urlTransform}
      >
        {children}
      </ReactMarkdown>
    </div>
  );
});
