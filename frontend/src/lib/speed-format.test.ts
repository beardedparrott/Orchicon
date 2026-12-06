// Parity test: the SAME vector file the Go formatter asserts (AC8).
//
// The vectors live in Go's testdata because the Go test is the one that has to be airtight about
// wire types; this file reads them across the language boundary with node:fs. If either formatter
// drifts, one of the two tests goes red with the vector's own name in the message.

import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import {
  LOW_SAMPLE_THRESHOLD,
  SPEED_UNSET,
  formatAvgDuration,
  formatRate,
  formatSpeed,
  formatSpeedSegments,
  isThinSpeed,
} from "./speed-format";
import type { SpeedSummary } from "../api/gen/orchicon/api/v1/ai_gateway_service_pb";

type VecSummary = {
  samples: number;
  durationSamples?: number;
  decodeSamples?: number;
  prefillSamples?: number;
  avgDurationMs?: number;
  avgDecodeTps?: number;
  avgPrefillTps?: number;
};
type Vec = { name: string; summary: VecSummary | null; want: string; thin: boolean };

// The Go testdata directory sits outside frontend/, so the path is relative to this module.
const VECTOR_PATH = new URL(
  "../../../internal/tui/screens/overview/testdata/speed_format_vectors.json",
  import.meta.url,
);

const vectors: Vec[] = JSON.parse(readFileSync(VECTOR_PATH, "utf8"));

describe("speed-format matches the shared vectors", () => {
  it("has vectors to check", () => {
    expect(vectors.length).toBeGreaterThanOrEqual(8);
  });

  for (const v of vectors) {
    it(v.name, () => {
      expect(formatSpeed(v.summary as SpeedSummary | null)).toBe(v.want);
      expect(isThinSpeed(v.summary as SpeedSummary | null)).toBe(v.thin);
    });
  }
});

describe("the rules behind the vectors", () => {
  it("renders unset as an em dash, never a zero", () => {
    expect(formatSpeed(null)).toBe(SPEED_UNSET);
    expect(formatSpeed(undefined)).toBe(SPEED_UNSET);
    expect(formatSpeed({ samples: 0 } as SpeedSummary)).toBe(SPEED_UNSET);
    expect(formatSpeed({ samples: 3, avgDecodeTps: 0 } as SpeedSummary)).toBe(SPEED_UNSET);
    for (const s of [null, { samples: 0 }, { samples: 3, avgDecodeTps: 0 }, { samples: 3, avgDurationMs: 0 }]) {
      expect(formatSpeed(s as SpeedSummary | null)).not.toContain("0 tok/s");
    }
  });

  it("rounds half up rather than to even", () => {
    expect(formatRate(42.5)).toBe("43");
    expect(formatRate(43.5)).toBe("44");
    expect(formatRate(999.6)).toBe("1000");
    expect(formatRate(1234)).toBe("1.2k");
  });

  it("scales a duration from milliseconds to minutes", () => {
    expect(formatAvgDuration(124)).toBe("124ms");
    expect(formatAvgDuration(6100)).toBe("6.1s");
    expect(formatAvgDuration(42000)).toBe("42s");
    expect(formatAvgDuration(125000)).toBe("2m05s");
  });

  it("keeps the sample count last so a renderer can style it", () => {
    const segs = formatSpeedSegments({
      samples: 5,
      avgDecodeTps: 42,
      avgDurationMs: 6100,
      avgPrefillTps: 1800,
    } as SpeedSummary);
    expect(segs[segs.length - 1]).toBe("n=5");
    expect(LOW_SAMPLE_THRESHOLD).toBe(3);
  });
});
