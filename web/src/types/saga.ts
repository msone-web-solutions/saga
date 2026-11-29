export type JobStatus = 'created' | 'manual' | 'queued' | 'running' | 'success' | 'failed' | 'canceled' | 'skipped';
export type RunStatus = 'running' | 'manual' | 'success' | 'failed' | 'superseded' | 'skipped' | 'landed';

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
    environment?: string;
    allow_failure?: boolean;
    artifacts?: string[];
    artifact_bytes?: number;
    artifacts_from?: string;
    reused_from?: string;
    started_by?: string;
    replaces?: string;
    replaced_by?: string;
};

export type Deployment = {
    id: string;
    repo: string;
    environment: string;
    sha: string;
    ref: string;
    job_id: string;
    pipeline_id: string;
    by?: string;
    time: string;
    status: 'success' | 'failed';
};

export type Zeitplan = { id: string; repo: string; ref: string; cron: string; text?: string; active: boolean; by?: string; last?: string; last_pipeline?: string; next?: string; variables?: Record<string, string> };

export type Kommentar = { id: string; by: string; text: string; time: string; file?: string; line?: number; sha?: string };
export type MergeRequest = {
    id: string;
    nr: number;
    repo: string;
    branch: string;
    target: string;
    title: string;
    text?: string;
    author: string;
    author_person?: string;
    status: 'open' | 'landed' | 'closed';
    created: string;
    updated: string;
    comments: Kommentar[];
    approvals: { by: string; sha: string; time: string }[];
    landing_id?: string;
};
export type RepoEinstellung = { approvals: number; mr_required: boolean; mails?: string[] };
export type MRAnsicht = {
    mr: MergeRequest;
    head: string;
    target_sha?: string;
    diff: string;
    commits: Commit[];
    pipeline: Run | null;
    landings: { id: string; status: string; note?: string }[];
    approvals_required: number;
    approvals_valid: number;
};
export type BaumEintrag = { name: string; path: string; type: 'file' | 'dir' | 'submodule'; size: number };
export type BlameZeile = { sha: string; author: string; time: string; title: string; text: string };

export type Umgebung = { name: string; current: Deployment | null; history: Deployment[] };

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
    source?: string;
    stages?: string[];
    notes?: string[];
};

export type Runner = { name: string; slots: number; busy: number; connected: string; tags?: string[]; executor?: string; untagged?: boolean; docker?: string; branches?: boolean };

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

export type LandingStatus = 'waiting' | 'testing' | 'landed' | 'failed' | 'conflict' | 'rejected';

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
        cold: number;
        landed: number;
        land_open: number;
        land_p50: number;
        land_p95: number;
        start_p50: number;
        start_p95: number;
        run_p50: number;
        run_p95: number;
    };
    server: { uptime_s: number; heap_mb: number; goroutines: number };
};
