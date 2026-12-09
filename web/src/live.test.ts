import { describe, expect, it } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import type { Job } from "./api";
import { applyEvent } from "./live";

const job = (id: string, status: string, pct: number | null): Job => ({
  id, queue: "steamcmd", instance_id: "chernarus_1", type: "download_mod", status, progress_pct: pct, error: null,
  requested_by: "dono", created_at: 1, started_at: 1, finished_at: null,
});

describe("applyEvent", () => {
  it("atualiza o progresso do job no cache sem refazer a consulta", () => {
    const qc = new QueryClient();
    qc.setQueryData(["jobs", "steamcmd"], [job("J1", "running", 10)]);
    applyEvent(qc, { type: "job", job: job("J1", "running", 55) });
    expect(qc.getQueryData<Job[]>(["jobs", "steamcmd"])?.[0].progress_pct).toBe(55);
  });

  it("job novo entra no topo; job terminado invalida instancias e deposito", () => {
    const qc = new QueryClient();
    qc.setQueryData(["jobs", "steamcmd"], [job("J1", "running", 10)]);
    qc.setQueryData(["instances"], []);
    qc.setQueryData(["depot"], []);
    applyEvent(qc, { type: "job", job: job("J2", "queued", null) });
    expect(qc.getQueryData<Job[]>(["jobs", "steamcmd"])?.map((j) => j.id)).toEqual(["J2", "J1"]);
    applyEvent(qc, { type: "job", job: job("J1", "completed", 100) });
    expect(qc.getQueryState(["instances"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["depot"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["jobs", "steamcmd"])?.isInvalidated).toBe(true);
  });

  it("mudanca de status invalida a lista e o detalhe da instancia", () => {
    const qc = new QueryClient();
    qc.setQueryData(["instance", "chernarus_1"], {});
    applyEvent(qc, { type: "instance", instance: "chernarus_1", status: "starting" });
    expect(qc.getQueryState(["instance", "chernarus_1"])?.isInvalidated).toBe(true);
  });

  it("job da fila instance atualiza instancias sem poluir a fila steamcmd", () => {
    const qc = new QueryClient();
    qc.setQueryData(["jobs", "steamcmd"], [job("J1", "running", 10)]);
    qc.setQueryData(["instances"], []);
    qc.setQueryData(["instance", "chernarus_1"], {});
    applyEvent(qc, {
      type: "job",
      job: {
        id: "INST-J1",
        queue: "instance",
        instance_id: "chernarus_1",
        type: "restart",
        status: "running",
        progress_pct: null,
        error: null,
        requested_by: "dono",
        created_at: 2,
        started_at: 2,
        finished_at: null,
      },
    });
    expect(qc.getQueryData<Job[]>(["jobs", "steamcmd"])?.map((j) => j.id)).toEqual(["J1"]);
    expect(qc.getQueryState(["instances"])?.isInvalidated).toBe(true);
    expect(qc.getQueryState(["instance", "chernarus_1"])?.isInvalidated).toBe(true);
  });
});