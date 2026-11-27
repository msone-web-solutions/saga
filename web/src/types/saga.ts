export type JobStatus = 'created' | 'manual' | 'queued' | 'running' | 'success' | 'failed' | 'canceled' | 'skipped';
export type RunStatus = 'running' | 'manual' | 'success' | 'failed' | 'superseded' | 'skipped' | 'gelandet';

export type Job = {
    id: string;
    pipeline_id: string;
    repo: string;
    ref: string;
    sha: string;
    name: string;
    image?: string;
    script: string[];
    status: JobStatus;
    runner?: string;
    sandbox?: string;
    queued: string;
    started?: string;
    finished?: string;
    exit_code: number;
    start_ms: number;
    duration_ms: number;
    stage?: string;
    when?: string;
    tags?: string[];
    umgebung?: string;
    allow_failure?: boolean;
    artefakte?: string[];
    artefakt_bytes?: number;
    artefakt_von?: string;
    uebernommen?: string;
    gestartet_von?: string;
    ersetzt?: string;
    ersetzt_durch?: string;
};

export type Deployment = {
    id: string;
    repo: string;
    umgebung: string;
    sha: string;
    ref: string;
    job_id: string;
    pipeline_id: string;
    von?: string;
    zeit: string;
    status: 'success' | 'failed';
};

export type Zeitplan = { id: string; repo: string; ref: string; cron: string; text?: string; aktiv: boolean; letzter?: string; naechster?: string; variablen?: Record<string, string> };

export type Kommentar = { id: string; von: string; text: string; zeit: string; datei?: string; zeile?: number; sha?: string };
export type MergeRequest = {
    id: string;
    nr: number;
    repo: string;
    branch: string;
    ziel: string;
    titel: string;
    text?: string;
    autor: string;
    status: 'offen' | 'gelandet' | 'geschlossen';
    erstellt: string;
    geaendert: string;
    kommentare: Kommentar[];
    freigaben: { von: string; sha: string; zeit: string }[];
};
export type RepoEinstellung = { freigaben: number; nur_mit_mr: boolean; mails?: string[] };
export type MRAnsicht = {
    mr: MergeRequest;
    head: string;
    diff: string;
    commits: Commit[];
    lauf: Run | null;
    landungen: { id: string; status: string; note?: string }[];
    freigaben_noetig: number;
    freigaben_gueltig: number;
};
export type BaumEintrag = { name: string; pfad: string; typ: 'datei' | 'ordner' | 'modul'; groesse: number };
export type BlameZeile = { sha: string; autor: string; zeit: string; titel: string; text: string };

export type Umgebung = { name: string; aktuell: Deployment | null; historie: Deployment[] };

export type Run = {
    id: string;
    repo: string;
    ref: string;
    sha: string;
    message: string;
    author: string;
    status: RunStatus;
    note?: string;
    created: string;
    finished?: string;
    jobs?: Job[];
    quelle?: string;
    stages?: string[];
    hinweise?: string[];
};

export type Runner = { name: string; slots: number; busy: number; connected: string; tags?: string[]; executor?: string; ohne_tags?: boolean; docker?: string; branches?: boolean };

export type SagaEvent = { seq: number; time: string; type: string; repo?: string; text: string };

export type SagaState = {
    runners: Runner[];
    pipelines: Run[];
    events: SagaEvent[];
    queued: number;
    running: number;
    total_pipelines: number;
    total_jobs: number;
};

export type Repo = {
    name: string;
    commits: number;
    branches: { name: string; sha: string }[];
};

export type Commit = {
    sha: string;
    author: string;
    time: string;
    subject: string;
    pipeline?: Run;
};

export type SagaPage<T> = { stream: string | null; down: boolean } & Partial<T>;

export type MetricBucket = {
    t: string;
    pushes: number;
    success: number;
    failed: number;
    superseded: number;
    skipped: number;
    running: number;
    start_p50: number;
    run_p50: number;
    run_p95: number;
};

export type MetricJob = {
    id: string;
    name: string;
    status: JobStatus;
    sandbox?: string;
    runner?: string;
    start_ms: number;
    duration_ms: number;
};

export type MetricRun = {
    id: string;
    repo: string;
    ref: string;
    sha: string;
    status: RunStatus;
    author: string;
    message: string;
    created: string;
    finished?: string;
    jobs: MetricJob[];
};

export type MetricHead = { repo: string; ref: string; sha: string; status: RunStatus; created: string };

export type LandingStatus = 'wartet' | 'testet' | 'gelandet' | 'rot' | 'konflikt' | 'abgelehnt';

export type Landing = {
    id: string;
    repo: string;
    branch: string;
    sha: string;
    target: string;
    by: string;
    status: LandingStatus;
    note?: string;
    base?: string;
    candidate?: string;
    pipeline_id?: string;
    attempts: number;
    fast_forward?: boolean;
    created: string;
    finished?: string;
};

export type Metrics = {
    now: string;
    window_min: number;
    bucket_s: number;
    buckets: MetricBucket[];
    recent: MetricRun[];
    landings: Landing[];
    heads: MetricHead[];
    runners: Runner[];
    events: SagaEvent[];
    queued: number;
    running: number;
    total_pipelines: number;
    total_jobs: number;
    totals: {
        pushes: number;
        success: number;
        failed: number;
        superseded: number;
        skipped: number;
        jobs: number;
        warm: number;
        kalt: number;
        gelandet: number;
        land_offen: number;
        land_p50: number;
        land_p95: number;
        start_p50: number;
        start_p95: number;
        run_p50: number;
        run_p95: number;
    };
    server: { uptime_s: number; heap_mb: number; goroutines: number };
};
