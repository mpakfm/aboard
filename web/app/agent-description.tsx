"use client";

import { useEffect, useState } from "react";
import { type BoardFile, type Member, versionUrl } from "./api";
import { useBoardFiles } from "./attachments";

function profilePath(file: BoardFile, board: string, agent: Member): boolean {
  const { by, size } = file.latest;
  if (file.board !== board || size > 16 * 1024 || !/^agent-profiles\/[a-z0-9-]+\.json$/.test(file.name)) return false;
  return by.kind === "human" ? by.name === agent.owner : by.name === agent.name && by.owner === agent.owner;
}

// Only the open card loads content. A renamed seat can still have a profile
// under its previous name. Verify the permanent member id even on an exact hit.
export function AgentDescription({ agent }: { agent: Member }) {
  const { board, files } = useBoardFiles();
  const exact = `agent-profiles/${agent.name}.json`;
  const paths = files.filter((f) => profilePath(f, board, agent))
    .sort((a, b) => Number(b.name === exact) - Number(a.name === exact) || b.latest.seq - a.latest.seq)
    .slice(0, 4)
    .map((f) => [f.name, versionUrl(board, f.id, f.latest.version)]);
  if (!paths.length || !agent.owner) return null;
  return <Description key={JSON.stringify([board, agent.id, agent.owner, paths])} paths={paths} board={board} owner={agent.owner} member={agent.id} />;
}

function Description({ paths, board, owner, member }: { paths: string[][]; board: string; owner: string; member: string }) {
  // The key changes when the selected immutable versions change.
  const [versions] = useState(paths);
  const [text, setText] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const load = async () => {
      for (const [name, url] of versions) {
        try {
          const response = await fetch(url, { signal, credentials: "same-origin" });
          if (!response.ok) continue;
          const p = await response.json();
          if (!signal.aborted && p?.schema === "aboard.agent.v1" && p.board === board &&
              p.owner === owner && p.memberId === member && typeof p.agent === "string" &&
              name === `agent-profiles/${p.agent}.json` && typeof p.description === "string" && p.description.trim()) {
            setText(p.description.trim());
            return;
          }
        } catch {
          if (signal.aborted) return;
          // A malformed or unavailable optional profile leaves the normal card usable.
        }
      }
    };
    void load();
    return () => controller.abort();
  }, [versions, board, owner, member]);
  if (!text) return null;
  return (
    <div className="agent-description min-w-0 text-meta">
      <p className="font-bold">Agent description</p>
      <p dir="auto" className="whitespace-pre-wrap [overflow-wrap:anywhere]">{text}</p>
    </div>
  );
}
