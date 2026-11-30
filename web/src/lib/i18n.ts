/**
 * Kleine Übersetzungshilfe: Englisch ist die Referenz, Deutsch ist wählbar.
 * Die Sprache steht je Browser in localStorage („lang“); beim ersten Besuch
 * entscheidet navigator.language (de* → Deutsch, sonst Englisch).
 *
 * t('key', { n: 3 })   → Text; {name} wird ersetzt. Bei n === 1 gewinnt „key_one“, falls vorhanden.
 * tr('key', { cmd: <code>…</code> }) → wie t, aber Platzhalter dürfen React-Elemente sein.
 */
import type { ReactNode } from 'react';
import { createElement, Fragment, useSyncExternalStore } from 'react';

export type Lang = 'en' | 'de';
export const LANGS: { value: Lang; label: string }[] = [
    { value: 'en', label: 'English' },
    { value: 'de', label: 'Deutsch' },
];

const en = {
    // Allgemein
    'common.name': 'Name',
    'common.example_device': 'e.g. MacBook',
    'common.failed_status': 'That did not work ({status}).',
    'common.remove_failed': 'Removing failed.',
    'common.live': 'live',
    'common.polling': 'polling every 3 s',
    'common.saga_down_title': 'Saga is not reachable.',
    'common.saga_down_text': 'The core is not responding. This page updates by itself once it is back.',

    // Navigation
    'nav.dashboard': 'Dashboard',
    'nav.repos': 'Repos',
    'nav.pipelines': 'Pipelines',
    'nav.runner': 'Runners',
    'nav.account': 'Account',
    'nav.logout': 'Sign out',
    'nav.sections': 'Sections',
    'brand.by': 'Made by',
    'brand.link': 'msone web solutions, opens msone.cloud',

    // Status von Jobs und Pipelines
    'status.created': 'waiting for previous stage',
    'status.manual': 'waiting for manual start',
    'status.queued': 'queued',
    'status.running': 'running',
    'status.success': 'passed',
    'status.failed': 'failed',
    'status.canceled': 'canceled',
    'status.superseded': 'superseded',
    'status.skipped': 'skipped',
    'status.landed': 'landed',
    'status.none': 'no pipeline',

    // Status in der Merge-Queue
    'landing.waiting': 'waiting',
    'landing.testing': 'testing',
    'landing.landed': 'landed',
    'landing.failed': 'failed',
    'landing.rejected': 'rejected',
    'landing.conflict': 'conflict',

    // Status von Merge-Requests
    'mr.status.open': 'open',
    'mr.status.landed': 'landed',
    'mr.status.closed': 'closed',

    // Anmeldung, Einrichtung
    'auth.show_password': 'Show password',
    'auth.hide_password': 'Hide password',
    'auth.language': 'Language',
    'login.title': 'Sign in to Saga',
    'login.head': 'Sign in',
    'login.passkey': 'Sign in with passkey',
    'login.or_password': 'or with password',
    'login.username': 'Username',
    'login.password': 'Password',
    'login.submit': 'Sign in',
    'login.failed': 'Sign-in failed.',
    'login.passkey_canceled': 'Passkey sign-in canceled.',
    'login.passkey_failed': 'Passkey sign-in failed.',
    'setup.title': 'Set up access',
    'setup.text': 'Choose your password. After that you can add a passkey under Account.',
    'setup.incomplete': 'The link is incomplete. Please open the full setup link.',
    'setup.mismatch': 'The two passwords do not match.',
    'setup.failed': 'Setup failed.',
    'setup.repeat': 'Repeat password',
    'setup.submit': 'Set password',
    'notfound.title': 'Page not found',
    'notfound.text': 'This address does not exist in Saga.',
    'notfound.head': 'Not found',
    'notfound.back': 'Go to dashboard',

    // Konto
    'account.title': 'Account',
    'account.signed_in_as': 'Signed in as {name}',
    'account.passkeys': 'Passkeys',
    'account.passkeys_text': 'Sign in without a password, with Touch ID, Face ID or a security key.',
    'account.no_passkey': 'No passkey yet.',
    'account.passkey_created': 'added {when}',
    'account.passkey_last_used': ' · last used {when}',
    'account.passkey_remove': 'Remove passkey {name}',
    'account.device_name': 'Device name',
    'account.passkey_add': 'Add passkey',
    'account.passkey_unsupported': 'This browser does not support passkeys.',
    'account.passkey_added': 'Passkey added.',
    'account.canceled': 'Canceled.',
    'account.passkey_add_failed': 'Could not add the passkey.',
    'account.passkey_removed': 'Passkey “{name}” removed.',
    'account.ssh': 'SSH keys',
    'account.ssh_text': 'For git clone and push over ssh:// – no token needed.',
    'account.password': 'Password',
    'account.password_text': 'Changing it signs out all other sessions.',
    'account.current_password': 'Current password',
    'account.new_password': 'New password (at least 12 characters)',
    'account.password_change': 'Change password',
    'account.password_changed': 'Password changed. Other sessions are signed out.',
    'account.password_change_failed': 'Change failed.',
    'account.appearance': 'Appearance',
    'account.appearance_text': 'Light, dark or like the system.',
    'account.language': 'Language',
    'account.language_text': 'Stored in this browser.',
    'appearance.light': 'Light',
    'appearance.dark': 'Dark',
    'appearance.system': 'System',

    // SSH-Schlüssel
    'ssh.added': 'SSH key added.',
    'ssh.removed': 'Key “{name}” removed.',
    'ssh.none': 'No SSH key yet.',
    'ssh.unnamed': 'unnamed',
    'ssh.remove': 'Remove SSH key {name}',
    'ssh.public_key': 'Public key (contents of ~/.ssh/id_ed25519.pub)',
    'ssh.placeholder': 'ssh-ed25519 AAAA… name@host',
    'ssh.add': 'Add SSH key',

    // Bausteine
    'job.reused': 'reused',
    'job.start_after_short': 'start {d}',
    'pipeline.notes': '{n} notes on the pipeline',
    'pipeline.notes_one': '{n} note on the pipeline',
    'pipeline.cancel': 'Cancel pipeline',
    'diff.no_files': 'This commit changes no files.',
    'log.empty': 'No output yet.',

    // Repos
    'repos.empty': 'No repo yet. One is created on the first push.',
    'repos.commits': '{n} commits',
    'repos.commits_one': '{n} commit',
    'repos.branches': '{n} branches',
    'repos.branches_one': '{n} branch',
    'repo.head': 'Repo',
    'repo.code': 'Code',
    'repo.mrs': 'Merge requests',
    'repo.branch': 'Branch',
    'repo.commits_on': 'Commits on {branch}',
    'repo.last_100': 'the last 100',
    'repo.no_commits': 'No commits on this branch.',
    'commit.head': 'Commit',

    // Pipelines
    'runs.newest_first': 'Newest first',
    'runs.count': '{shown} of {total}',
    'runs.empty': 'No push yet.',

    // Runner
    'runner.title': 'Runners ({n})',
    'runner.none': 'No runner connected. Start one with {cmd}; add tags with {tags}.',
    'runner.col_busy': 'Busy',
    'runner.col_executor': 'Executor',
    'runner.col_tags': 'Tags',
    'runner.col_docker': 'Docker access',
    'runner.col_connected': 'Connected since',
    'runner.all_untagged': 'all untagged',
    'runner.docker_branches': ', branches too',
    'runner.docker_main': ', main/tags only',

    // Tokens
    'tokens.title': 'Tokens (runners and machines)',
    'tokens.kind_runner': 'Runner (all jobs)',
    'tokens.kind_runner_branches': 'Runner for branches only (no secrets)',
    'tokens.kind_read': 'read',
    'tokens.kind_machine': 'write – agent or script',
    'tokens.kind_person': 'write – personal',
    'tokens.role': 'Role',
    'tokens.user': 'User',
    'tokens.create': 'Create token',
    'tokens.shown_once': 'Token for {name} – shown only now:',
    'tokens.runner_hint': 'Put it in a file (0600) on the runner machine and start: {cmd}',
    'tokens.owned_by': 'owned by {owner}',
    'tokens.branches_only': 'branches only',
    'tokens.machine': 'machine',
    'tokens.unassigned': 'not assigned – blocks approvals',
    'tokens.only_repos': 'only {repos}',
    'tokens.revoke': 'Revoke',
    'tokens.revoked': 'Token {name} revoked.',
    'tokens.revoke_failed': 'Revoking failed.',

    // Umgebungen
    'env.title': 'Environments',
    'env.no_green': 'no successful deploy yet',
    'env.rollback': 'Roll back',
    'env.rollback_failed': 'Rolling back {env} to {sha} failed ({status}).',

    // Pipelines starten, Zeitpläne
    'sched.title': 'Pipelines and schedules',
    'sched.run_for': 'Run pipeline',
    'sched.started': 'Pipeline {id} for {branch} started.',
    'sched.start_failed': 'Start failed ({status}).',
    'sched.deleted': 'Schedule {cron} deleted.',
    'sched.delete_failed': 'Delete failed ({status}).',
    'sched.none': 'No schedules. Create one with {cmd}.',
    'sched.on': 'on {ref}',
    'sched.next': 'next {when}',
    'sched.off': 'off',
    'sched.last': ' · last {when}',
    'sched.delete': 'Delete schedule {cron}',

    // Merge-Requests
    'mrs.all': 'All',
    'mrs.empty': 'No merge requests yet.',
    'mrs.comments': '{n} comments',
    'mrs.comments_one': '{n} comment',
    'mrs.new': 'New merge request',
    'mrs.choose_branch': 'Choose branch',
    'mrs.title': 'Title',
    'mrs.description': 'Description',
    'mrs.create': 'Create merge request',
    'mrs.create_failed': 'Could not create it ({status}).',
    'mrs.rules': 'Rules for main',
    'mrs.rule_approvals': 'Approvals from others before a merge request lands',
    'mrs.rule_mr_required': 'Land only through a merge request (also for {cmd})',
    'mrs.rule_mails': 'Email to (main failed, landing rejected, deploy)',
    'mrs.rule_mails_placeholder': 'team@example.com, anna@example.com',
    'mrs.save_rules': 'Save rules',
    'mrs.rules_saved': 'Rules saved.',
    'mrs.rules_admin': 'Only an admin can change rules.',
    'mrs.save_failed': 'Saving failed ({status}).',
    'mr.head': 'Merge request',
    'mr.meta': '{branch} → {target} · by {author} · {when} · at {head}',
    'mr.branch_deleted': 'branch deleted',
    'mr.approvals': 'Approvals {valid}',
    'mr.approvals_of': ' of {n} required',
    'mr.approval_current': 'valid for the current head',
    'mr.approval_old': 'valid only for an older head',
    'mr.approve': 'Approve',
    'mr.unapprove': 'Withdraw approval',
    'mr.land': 'Land',
    'mr.close': 'Close',
    'mr.reopen': 'Reopen',
    'mr.pipeline_and_landings': 'Pipeline and landings',
    'mr.pipeline_on': 'Pipeline {id} on {ref}',
    'mr.no_pipeline': 'No pipeline for this head yet.',
    'mr.commits': 'Commits ({n})',
    'mr.no_commits': 'No commits compared to {target}.',
    'mr.discussion': 'Discussion ({n})',
    'mr.on_sha': ' · on {sha}',
    'mr.comment': 'Comment',
    'mr.submit_comment': 'Add comment',

    // Code
    'code.head': 'Code',
    'code.path': 'Path',
    'code.files': 'Files',
    'code.empty_dir': 'Empty folder.',
    'code.download': 'Download',
    'code.too_large': 'File is too large to display.',
    'code.binary': 'Binary file – download only.',
    'code.history': 'History',
    'code.history_of': 'History of {path}',
    'code.no_commits': 'No commits.',

    // Job
    'job.head': 'Job',
    'job.start': 'Start',
    'job.retry': 'Retry',
    'job.artifacts': 'Artifacts',
    'job.repo': 'Repo',
    'job.branch': 'Branch',
    'job.commit': 'Commit',
    'job.image': 'Image',
    'job.on_runner': 'directly on the runner',
    'job.stage': 'Stage',
    'job.environment': 'Environment',
    'job.runner': 'Runner',
    'job.start_after': 'Start after',
    'job.duration': 'Duration',
    'job.running': 'running',
    'job.queued_at': 'queued {when}',
    'job.started_by': ' · started by {who}',
    'job.reused_from': ' · reused from {id}',
    'job.was_retried': ' · was retried',
    'job.to_retry': 'Go to retry {id}',
    'job.log': 'Log',

    // Leitstand
    'dash.hud': 'Saga // Dashboard',
    'dash.down': 'The core is not responding.',
    'dash.down_text': 'Start it with {cmd} in the core folder. This page connects by itself once it is running.',
    'dash.quiet': 'still quiet',
    'dash.trend_pct': '{sign}{pct} % vs. first half',
    'dash.trend_recent': '↗ {n} of them in the last half hour',
    'dash.live': 'live · every second',
    'dash.offline': 'core unreachable · last state',
    'dash.runs_hour': 'Pipelines · last hour',
    'dash.run_unit': 'pipelines',
    'dash.run_unit_one': 'pipeline',
    'dash.green_rate': 'Pass rate',
    'dash.green_of': '{ok} passed of {n} finished pipelines',
    'dash.stage_info': '{n} branches · {busy}/{slots} slots',
    'dash.branch': 'Branch',
    'dash.last': 'last {time} · {sha}',
    'dash.to_repo': 'Open repo',
    'dash.green_branch': 'Passed on this branch',
    'dash.green_branch_count': '{ok} / {n} pipelines',
    'dash.no_result': 'no result yet',
    'dash.no_push': 'No push yet',
    'dash.push_to_start': 'Push to job start, median',
    'dash.push_to_result': 'Push to result, median',
    'dash.land_median': 'Request to landed, median · 95 % under {s} s',
    'dash.land': 'Request to landed',
    'dash.job_unit': 'jobs',
    'dash.job_unit_one': 'job',
    'dash.waiting_slots': 'waiting · {busy}/{slots} slots busy',
    'dash.queue': 'Merge queue',
    'dash.queue_counts': '{landed} landed · {open} open',
    'dash.nothing_landed': 'Nothing landed yet',
    'dash.queue_hint': 'Push a branch, then saga land',
    'dash.fast_forward': ' · fast-forward',
    'dash.filter_placeholder': 'Filter branch or repo …',
    'dash.filter_label': 'Filter branches',
    'dash.filter': 'Filter',
    'dash.runner_load': 'Runner load',
    'dash.n_running': '{n} running',
    'dash.n_waiting': '{n} waiting',
    'dash.warm_sandboxes': 'Warm sandboxes',
    'dash.n_warm': '{n} warm',
    'dash.n_cold': '{n} cold',
    'dash.push_to_start_title': 'Push to job start',
    'dash.p95_ms': '95 % under {n} ms',
    'dash.push_to_result_title': 'Push to result',
    'dash.branches': 'Branches',
    'dash.col_status': 'Status',
    'dash.col_branch': 'Repo and branch',
    'dash.col_history': 'Last runs',
    'dash.col_duration': 'Duration',
    'dash.col_time': 'Pushed',
    'dash.no_match': 'No branch matches the filter.',
    'dash.activity': 'Activity · last hour',
    'dash.activity_legend': 'Bars: pipelines per minute, green passed, red failed',
    'dash.slots_busy': '{busy} of {slots} slots busy',
    'dash.chart_label': 'Push to result over {n} intervals, at most {s} seconds',
    'dash.now': 'now',
    'dash.stage_label': 'Core and branches',
    'dash.core': 'Core',
    'dash.plus_waiting': ' +{n} waiting',
    'dash.running_now': 'running now',
} as const;

export type Key = keyof typeof en;

const de: Record<Key, string> = {
    'common.name': 'Name',
    'common.example_device': 'z. B. MacBook',
    'common.failed_status': 'Hat nicht geklappt ({status}).',
    'common.remove_failed': 'Entfernen fehlgeschlagen.',
    'common.live': 'live',
    'common.polling': 'fragt alle 3 s nach',
    'common.saga_down_title': 'Saga ist nicht erreichbar.',
    'common.saga_down_text': 'Der Kern antwortet nicht. Sobald er wieder läuft, erscheint diese Seite von selbst.',

    'nav.dashboard': 'Leitstand',
    'nav.repos': 'Repos',
    'nav.pipelines': 'Läufe',
    'nav.runner': 'Runner',
    'nav.account': 'Konto',
    'nav.logout': 'Abmelden',
    'nav.sections': 'Bereiche',
    'brand.by': 'Ein Werkzeug von',
    'brand.link': 'msone web solutions, öffnet msone.cloud',

    'status.created': 'wartet auf Vorgänger',
    'status.manual': 'wartet auf Start',
    'status.queued': 'wartet',
    'status.running': 'läuft',
    'status.success': 'grün',
    'status.failed': 'rot',
    'status.canceled': 'abgebrochen',
    'status.superseded': 'überholt',
    'status.skipped': 'übersprungen',
    'status.landed': 'gelandet',
    'status.none': 'kein Lauf',

    'landing.waiting': 'wartet',
    'landing.testing': 'testet',
    'landing.landed': 'gelandet',
    'landing.failed': 'rot',
    'landing.rejected': 'abgelehnt',
    'landing.conflict': 'Konflikt',

    'mr.status.open': 'offen',
    'mr.status.landed': 'gelandet',
    'mr.status.closed': 'geschlossen',

    'auth.show_password': 'Passwort zeigen',
    'auth.hide_password': 'Passwort verbergen',
    'auth.language': 'Sprache',
    'login.title': 'Bei Saga anmelden',
    'login.head': 'Anmelden',
    'login.passkey': 'Mit Passkey anmelden',
    'login.or_password': 'oder mit Passwort',
    'login.username': 'Benutzername',
    'login.password': 'Passwort',
    'login.submit': 'Anmelden',
    'login.failed': 'Anmeldung fehlgeschlagen.',
    'login.passkey_canceled': 'Passkey-Anmeldung abgebrochen.',
    'login.passkey_failed': 'Passkey-Anmeldung fehlgeschlagen.',
    'setup.title': 'Zugang einrichten',
    'setup.text': 'Lege dein Passwort fest. Danach kannst du unter Konto einen Passkey hinzufügen.',
    'setup.incomplete': 'Der Link ist unvollständig. Bitte den ganzen Einrichtungslink öffnen.',
    'setup.mismatch': 'Die beiden Passwörter stimmen nicht überein.',
    'setup.failed': 'Einrichtung fehlgeschlagen.',
    'setup.repeat': 'Passwort wiederholen',
    'setup.submit': 'Passwort festlegen',
    'notfound.title': 'Seite nicht gefunden',
    'notfound.text': 'Diese Adresse gibt es in Saga nicht.',
    'notfound.head': 'Nicht gefunden',
    'notfound.back': 'Zum Leitstand',

    'account.title': 'Konto',
    'account.signed_in_as': 'Angemeldet als {name}',
    'account.passkeys': 'Passkeys',
    'account.passkeys_text': 'Anmelden ohne Passwort, mit Touch ID, Face ID oder Sicherheitsschlüssel.',
    'account.no_passkey': 'Noch kein Passkey angelegt.',
    'account.passkey_created': 'angelegt {when}',
    'account.passkey_last_used': ' · zuletzt benutzt {when}',
    'account.passkey_remove': 'Passkey {name} entfernen',
    'account.device_name': 'Name des Geräts',
    'account.passkey_add': 'Passkey hinzufügen',
    'account.passkey_unsupported': 'Dieser Browser unterstützt keine Passkeys.',
    'account.passkey_added': 'Passkey hinzugefügt.',
    'account.canceled': 'Abgebrochen.',
    'account.passkey_add_failed': 'Passkey konnte nicht angelegt werden.',
    'account.passkey_removed': 'Passkey „{name}“ entfernt.',
    'account.ssh': 'SSH-Schlüssel',
    'account.ssh_text': 'Für git clone und push über ssh:// – ohne Token.',
    'account.password': 'Passwort',
    'account.password_text': 'Nach dem Ändern sind alle anderen Sitzungen abgemeldet.',
    'account.current_password': 'Aktuelles Passwort',
    'account.new_password': 'Neues Passwort (mindestens 12 Zeichen)',
    'account.password_change': 'Passwort ändern',
    'account.password_changed': 'Passwort geändert. Andere Sitzungen sind abgemeldet.',
    'account.password_change_failed': 'Ändern fehlgeschlagen.',
    'account.appearance': 'Darstellung',
    'account.appearance_text': 'Hell, dunkel oder wie das System.',
    'account.language': 'Sprache',
    'account.language_text': 'Wird in diesem Browser gespeichert.',
    'appearance.light': 'Hell',
    'appearance.dark': 'Dunkel',
    'appearance.system': 'System',

    'ssh.added': 'SSH-Schlüssel hinzugefügt.',
    'ssh.removed': 'Schlüssel „{name}“ entfernt.',
    'ssh.none': 'Noch kein SSH-Schlüssel hinterlegt.',
    'ssh.unnamed': 'ohne Namen',
    'ssh.remove': 'SSH-Schlüssel {name} entfernen',
    'ssh.public_key': 'Öffentlicher Schlüssel (Inhalt von ~/.ssh/id_ed25519.pub)',
    'ssh.placeholder': 'ssh-ed25519 AAAA… name@rechner',
    'ssh.add': 'SSH-Schlüssel hinzufügen',

    'job.reused': 'übernommen',
    'job.start_after_short': 'Start {d}',
    'pipeline.notes': '{n} Hinweise zur Pipeline',
    'pipeline.notes_one': '{n} Hinweis zur Pipeline',
    'pipeline.cancel': 'Lauf abbrechen',
    'diff.no_files': 'Dieser Commit ändert keine Dateien.',
    'log.empty': 'Noch keine Ausgabe.',

    'repos.empty': 'Noch kein Repo. Es entsteht beim ersten Push.',
    'repos.commits': '{n} Commits',
    'repos.commits_one': '{n} Commit',
    'repos.branches': '{n} Branches',
    'repos.branches_one': '{n} Branch',
    'repo.head': 'Repo',
    'repo.code': 'Code',
    'repo.mrs': 'Merge-Requests',
    'repo.branch': 'Branch',
    'repo.commits_on': 'Commits auf {branch}',
    'repo.last_100': 'die letzten 100',
    'repo.no_commits': 'Keine Commits auf diesem Branch.',
    'commit.head': 'Commit',

    'runs.newest_first': 'Neueste zuerst',
    'runs.count': '{shown} von {total}',
    'runs.empty': 'Noch kein Push.',

    'runner.title': 'Runner ({n})',
    'runner.none': 'Kein Runner verbunden. Starten mit {cmd}; Tags mit {tags}.',
    'runner.col_busy': 'Belegt',
    'runner.col_executor': 'Ausführung',
    'runner.col_tags': 'Tags',
    'runner.col_docker': 'Docker-Zugang',
    'runner.col_connected': 'Verbunden seit',
    'runner.all_untagged': 'alle ohne Tags',
    'runner.docker_branches': ', auch Branches',
    'runner.docker_main': ', nur main/Tags',

    'tokens.title': 'Tokens (Runner und Maschinen)',
    'tokens.kind_runner': 'Runner (alle Jobs)',
    'tokens.kind_runner_branches': 'Runner nur für Branches (keine Secrets)',
    'tokens.kind_read': 'lesen',
    'tokens.kind_machine': 'schreiben – Agent oder Skript',
    'tokens.kind_person': 'schreiben – persönlich',
    'tokens.role': 'Rolle',
    'tokens.user': 'Benutzer',
    'tokens.create': 'Token anlegen',
    'tokens.shown_once': 'Token für {name} – wird nur jetzt angezeigt:',
    'tokens.runner_hint': 'Auf dem Runner-Rechner in eine Datei (0600) legen und starten: {cmd}',
    'tokens.owned_by': 'gehört {owner}',
    'tokens.branches_only': 'nur Branches',
    'tokens.machine': 'Maschine',
    'tokens.unassigned': 'nicht zugeordnet – sperrt Freigaben',
    'tokens.only_repos': 'nur {repos}',
    'tokens.revoke': 'Entziehen',
    'tokens.revoked': 'Token {name} entzogen.',
    'tokens.revoke_failed': 'Entziehen fehlgeschlagen.',

    'env.title': 'Umgebungen',
    'env.no_green': 'noch kein grüner Deploy',
    'env.rollback': 'zurückrollen',
    'env.rollback_failed': 'Zurückrollen von {env} auf {sha} hat nicht geklappt ({status}).',

    'sched.title': 'Läufe und Zeitpläne',
    'sched.run_for': 'Lauf für {branch} starten',
    'sched.started': 'Lauf {id} für {branch} gestartet.',
    'sched.start_failed': 'Start hat nicht geklappt ({status}).',
    'sched.deleted': 'Zeitplan {cron} gelöscht.',
    'sched.delete_failed': 'Löschen hat nicht geklappt ({status}).',
    'sched.none': 'Keine Zeitpläne. Anlegen mit {cmd}.',
    'sched.on': 'auf {ref}',
    'sched.next': 'nächster {when}',
    'sched.off': 'aus',
    'sched.last': ' · zuletzt {when}',
    'sched.delete': 'Zeitplan {cron} löschen',

    'mrs.all': 'Alle',
    'mrs.empty': 'Noch keine Merge-Requests.',
    'mrs.comments': '{n} Kommentare',
    'mrs.comments_one': '{n} Kommentar',
    'mrs.new': 'Neuer Merge-Request',
    'mrs.choose_branch': 'Branch wählen',
    'mrs.title': 'Titel',
    'mrs.description': 'Beschreibung',
    'mrs.create': 'Merge-Request anlegen',
    'mrs.create_failed': 'Anlegen hat nicht geklappt ({status}).',
    'mrs.rules': 'Regeln für main',
    'mrs.rule_approvals': 'Freigaben anderer, bevor ein Merge-Request landet',
    'mrs.rule_mr_required': 'Landen nur über einen Merge-Request (auch für {cmd})',
    'mrs.rule_mails': 'Mail an (main rot, Landung abgelehnt, Deploy)',
    'mrs.rule_mails_placeholder': 'team@firma.de, anna@firma.de',
    'mrs.save_rules': 'Regeln speichern',
    'mrs.rules_saved': 'Regeln gespeichert.',
    'mrs.rules_admin': 'Regeln ändert nur ein Admin.',
    'mrs.save_failed': 'Speichern hat nicht geklappt ({status}).',
    'mr.head': 'Merge-Request',
    'mr.meta': '{branch} → {target} · von {author} · {when} · Stand {head}',
    'mr.branch_deleted': 'Branch gelöscht',
    'mr.approvals': 'Freigaben {valid}',
    'mr.approvals_of': ' von {n} nötig',
    'mr.approval_current': 'gilt für den aktuellen Stand',
    'mr.approval_old': 'gilt nur für einen älteren Stand',
    'mr.approve': 'Freigeben',
    'mr.unapprove': 'Freigabe zurücknehmen',
    'mr.land': 'Landen',
    'mr.close': 'Schließen',
    'mr.reopen': 'Wieder öffnen',
    'mr.pipeline_and_landings': 'Lauf und Landungen',
    'mr.pipeline_on': 'Lauf {id} auf {ref}',
    'mr.no_pipeline': 'Für diesen Stand gibt es noch keinen Lauf.',
    'mr.commits': 'Commits ({n})',
    'mr.no_commits': 'Keine Commits gegenüber {target}.',
    'mr.discussion': 'Diskussion ({n})',
    'mr.on_sha': ' · zu {sha}',
    'mr.comment': 'Kommentar',
    'mr.submit_comment': 'Kommentieren',

    'code.head': 'Code',
    'code.path': 'Pfad',
    'code.files': 'Dateien',
    'code.empty_dir': 'Leerer Ordner.',
    'code.download': 'Herunterladen',
    'code.too_large': 'Datei ist zu groß für die Anzeige.',
    'code.binary': 'Binärdatei – nur zum Herunterladen.',
    'code.history': 'Historie',
    'code.history_of': 'Historie von {path}',
    'code.no_commits': 'Keine Commits.',

    'job.head': 'Job',
    'job.start': 'Starten',
    'job.retry': 'Wiederholen',
    'job.artifacts': 'Artefakte',
    'job.repo': 'Repo',
    'job.branch': 'Branch',
    'job.commit': 'Commit',
    'job.image': 'Image',
    'job.on_runner': 'direkt auf dem Runner',
    'job.stage': 'Stufe',
    'job.environment': 'Umgebung',
    'job.runner': 'Runner',
    'job.start_after': 'Start nach',
    'job.duration': 'Dauer',
    'job.running': 'läuft',
    'job.queued_at': 'eingereiht {when}',
    'job.started_by': ' · gestartet von {who}',
    'job.reused_from': ' · übernommen aus {id}',
    'job.was_retried': ' · wurde wiederholt',
    'job.to_retry': 'Zur Wiederholung {id}',
    'job.log': 'Log',

    'dash.hud': 'Saga // Leitstand',
    'dash.down': 'Der Kern antwortet nicht.',
    'dash.down_text': 'Starte ihn mit {cmd} im Ordner des Kerns. Die Seite verbindet sich von selbst, sobald er läuft.',
    'dash.quiet': 'noch ruhig',
    'dash.trend_pct': '{sign}{pct} % zur ersten Hälfte',
    'dash.trend_recent': '↗ {n} davon in der letzten halben Stunde',
    'dash.live': 'live · jede Sekunde',
    'dash.offline': 'Kern nicht erreichbar · letzter Stand',
    'dash.runs_hour': 'Läufe · letzte Stunde',
    'dash.run_unit': 'Läufe',
    'dash.run_unit_one': 'Lauf',
    'dash.green_rate': 'Grün-Quote',
    'dash.green_of': '{ok} grün von {n} fertigen Läufen',
    'dash.stage_info': '{n} Branches · {busy}/{slots} Plätze',
    'dash.branch': 'Branch',
    'dash.last': 'zuletzt {time} · {sha}',
    'dash.to_repo': 'Zum Repo',
    'dash.green_branch': 'Grün auf diesem Branch',
    'dash.green_branch_count': '{ok} / {n} Läufe',
    'dash.no_result': 'noch kein Ergebnis',
    'dash.no_push': 'Noch kein Push',
    'dash.push_to_start': 'Push bis Jobstart, Median',
    'dash.push_to_result': 'Push bis Ergebnis, Median',
    'dash.land_median': 'Anmelden bis gelandet, Median · 95 % unter {s} s',
    'dash.land': 'Anmelden bis gelandet',
    'dash.job_unit': 'Jobs',
    'dash.job_unit_one': 'Job',
    'dash.waiting_slots': 'wartet · {busy}/{slots} Plätze belegt',
    'dash.queue': 'Merge-Queue',
    'dash.queue_counts': '{landed} gelandet · {open} offen',
    'dash.nothing_landed': 'Noch nichts gelandet',
    'dash.queue_hint': 'Branch pushen, dann saga land',
    'dash.fast_forward': ' · vorgespult',
    'dash.filter_placeholder': 'Branch oder Repo filtern …',
    'dash.filter_label': 'Branches filtern',
    'dash.filter': 'Filtern',
    'dash.runner_load': 'Runner-Auslastung',
    'dash.n_running': '{n} laufen',
    'dash.n_waiting': '{n} warten',
    'dash.warm_sandboxes': 'Warme Sandboxes',
    'dash.n_warm': '{n} warm',
    'dash.n_cold': '{n} kalt',
    'dash.push_to_start_title': 'Push bis Jobstart',
    'dash.p95_ms': '95 % unter {n} ms',
    'dash.push_to_result_title': 'Push bis Ergebnis',
    'dash.branches': 'Branches',
    'dash.col_status': 'Status',
    'dash.col_branch': 'Repo und Branch',
    'dash.col_history': 'Letzte Läufe',
    'dash.col_duration': 'Dauer',
    'dash.col_time': 'Push',
    'dash.no_match': 'Kein Branch passt zum Filter.',
    'dash.activity': 'Aktivität · letzte Stunde',
    'dash.activity_legend': 'Balken: Läufe pro Minute, grün bestanden, rot fehlgeschlagen',
    'dash.slots_busy': '{busy} von {slots} Plätzen belegt',
    'dash.chart_label': 'Push bis Ergebnis über {n} Abschnitte, höchstens {s} Sekunden',
    'dash.now': 'jetzt',
    'dash.stage_label': 'Kern und Branches',
    'dash.core': 'Kern',
    'dash.plus_waiting': ' +{n} warten',
    'dash.running_now': 'laufen gerade',
};

const woerterbuecher: Record<Lang, Record<string, string>> = { en, de };
const SPEICHER = 'lang';

function ermitteln(): Lang {
    try {
        const s = localStorage.getItem(SPEICHER);
        if (s === 'en' || s === 'de') {
            return s;
        }
    } catch {
        // localStorage gesperrt (privates Fenster): Browser-Sprache nehmen
    }
    const nav = typeof navigator !== 'undefined' ? (navigator.language ?? '') : '';

    return nav.toLowerCase().startsWith('de') ? 'de' : 'en';
}

let lang: Lang = ermitteln();
const hoerer = new Set<() => void>();

function htmlLang() {
    if (typeof document !== 'undefined') {
        document.documentElement.lang = lang;
    }
}
htmlLang();

export function getLang(): Lang {
    return lang;
}

export function setLang(l: Lang) {
    lang = l;
    try {
        localStorage.setItem(SPEICHER, l);
    } catch {
        // nicht speicherbar: gilt dann nur bis zum Neuladen
    }
    htmlLang();
    hoerer.forEach((h) => h());
}

/** Abonniert die Sprache: die Komponente rendert beim Umschalten neu. */
export function useLang(): Lang {
    return useSyncExternalStore(
        (h) => {
            hoerer.add(h);
            return () => hoerer.delete(h);
        },
        () => lang,
        () => lang,
    );
}

/** Locale für Datum und Zahlen. Englisch mit 24-Stunden-Uhr und Tag vor Monat (en-GB). */
export function locale(): string {
    return lang === 'de' ? 'de-DE' : 'en-GB';
}

type Params = Record<string, string | number>;

function vorlage(key: Key, params?: Record<string, unknown>): string {
    const d = woerterbuecher[lang];
    if (params && params.n === 1 && d[`${key}_one`] !== undefined) {
        return d[`${key}_one`];
    }

    return d[key] ?? en[key] ?? key;
}

export function t(key: Key, params?: Params): string {
    const s = vorlage(key, params);
    if (!params) {
        return s;
    }

    return s.replace(/\{(\w+)\}/g, (m, k: string) => (k in params ? String(params[k]) : m));
}

/** Wie t, aber Platzhalter dürfen React-Elemente sein (z. B. <code>…</code>). */
export function tr(key: Key, params: Record<string, ReactNode>): ReactNode {
    const teile = vorlage(key, params).split(/(\{\w+\})/);
    const kinder = teile.filter((x) => x !== '').map((x) => {
        const m = /^\{(\w+)\}$/.exec(x);

        return m && m[1] in params ? params[m[1]] : x;
    });

    return createElement(Fragment, null, ...kinder);
}

/** Bekannte Statuswerte übersetzen, unbekannte unverändert zeigen. */
export function statusText(status: string): string {
    const k = `status.${status}` as Key;

    return k in en ? t(k) : status;
}

export function landingText(status: string): string {
    const k = `landing.${status}` as Key;

    return k in en ? t(k) : status;
}

export function mrStatusText(status: string): string {
    const k = `mr.status.${status}` as Key;

    return k in en ? t(k) : status;
}
