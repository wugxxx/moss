import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import process from 'node:process';
import { clearTimeout, setTimeout } from 'node:timers';
import { openDatabase, createSqliteWorkspace } from '@moss/local-db';
import { commandContext } from '@moss/client';
import { seed } from '../../../src/data/seed.js';

const root = await mkdtemp(join(tmpdir(), 'moss-mygo-smoke-'));
const legacy = join(root, 'legacy');
const database = join(legacy, 'workspace.sqlite3');
const executable = resolve(process.argv[2] ?? 'apps/mygo/build/darwin-arm64/Moss.app/Contents/MacOS/Moss');
const env = {
  ...process.env,
  MOSS_LEGACY_USER_DATA: legacy,
  MOSS_MYGO_DATA_DIR: join(root, 'mygo'),
  MOSS_SYNC_URL: '',
  MOSS_MYGO_SMOKE: '1',
  MOSS_MYGO_SMOKE_HOLD: '0',
};

function runWithEnv(environment, ...args) {
  const result = spawnSync(executable, args, { env: environment, encoding: 'utf8', timeout: 45_000 });
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stderr || result.stdout);
  return result.stderr + result.stdout;
}

function run(...args) {
  return runWithEnv(env, ...args);
}

function localDay() {
  const now = new Date();
  return [now.getFullYear(), String(now.getMonth() + 1).padStart(2, '0'), String(now.getDate()).padStart(2, '0')].join('-');
}

try {
  const db = openDatabase({ path: database });
  const workspace = createSqliteWorkspace(db, { initialSnapshot: seed() });
  const context = () => commandContext('local', 'm1', workspace.deviceId);
  const project = await workspace.client.execute({ ...context(), type: 'project.create', payload: { name: 'Legacy project' } });
  assert.equal(project.ok, true);
  const bytes = new Uint8Array([4, 5, 6]);
  const attachmentDirectory = randomUUID();
  const attachmentName = `${randomUUID()}.txt`;
  const storageKey = `attachments/${attachmentDirectory}/${attachmentName}`;
  const attachmentPath = join(legacy, 'attachments', attachmentDirectory, attachmentName);
  await mkdir(join(legacy, 'attachments', attachmentDirectory), { recursive: true });
  await writeFile(attachmentPath, bytes);
  const file = {
    storageKey,
    name: 'legacy.txt',
    contentType: 'text/plain',
    byteSize: bytes.byteLength,
    sha256: createHash('sha256').update(bytes).digest('hex'),
  };
  const task = await workspace.client.execute({
    ...context(),
    type: 'task.create',
    payload: {
      title: 'Legacy task',
      projectId: project.affected.ids[0],
      due: localDay(),
      attachments: [{ ...file, id: 'legacy-attachment', type: 'other', size: '3 B', by: 'm1', at: Date.now() }],
    },
  });
  assert.equal(task.ok, true, task.error?.message);
  db.close();
  await writeFile(join(legacy, 'device-state.json'), JSON.stringify({ prefs: { language: 'en' }, views: {}, collapsed: true }));

  const initialSmoke = run();
  assert.match(initialSmoke, /desktop smoke passed/);
  process.stdout.write(initialSmoke);

  const restartRoot = join(root, 'restart');
  const restartLegacy = join(restartRoot, 'legacy');
  const restartMygo = join(restartRoot, 'mygo');
  await mkdir(restartLegacy, { recursive: true });
  const restartDb = openDatabase({ path: join(restartLegacy, 'workspace.sqlite3') });
  const restartWorkspace = createSqliteWorkspace(restartDb, { initialSnapshot: seed() });
  const restartContext = () => commandContext('local', 'm1', restartWorkspace.deviceId);
  const restartProject = await restartWorkspace.client.execute({ ...restartContext(), type: 'project.create', payload: { name: 'Restart legacy project' } });
  assert.equal(restartProject.ok, true);
  const restartTask = await restartWorkspace.client.execute({
    ...restartContext(),
    type: 'task.create',
    payload: { title: 'Legacy task', projectId: restartProject.affected.ids[0], due: localDay() },
  });
  assert.equal(restartTask.ok, true, restartTask.error?.message);
  restartDb.close();
  const hold = spawn(executable, [], {
    env: { ...env, MOSS_LEGACY_USER_DATA: restartLegacy, MOSS_MYGO_DATA_DIR: restartMygo, MOSS_MYGO_SMOKE_HOLD: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const exitPromise = once(hold, 'exit');
  let holdOutput = '';
  let holdTimer;
  const holdReady = new Promise((settle, reject) => {
    holdTimer = setTimeout(() => {
      hold.kill('SIGKILL');
      reject(new Error(`hold smoke timed out\n${holdOutput}`));
    }, 45_000);
    const onOutput = chunk => {
      holdOutput += chunk.toString();
      if (holdOutput.includes('desktop smoke passed')) {
        clearTimeout(holdTimer);
        settle();
      }
    };
    hold.stdout.on('data', onOutput);
    hold.stderr.on('data', onOutput);
    hold.once('error', error => {
      clearTimeout(holdTimer);
      reject(error);
    });
    hold.once('exit', (code, signal) => {
      if (!holdOutput.includes('desktop smoke passed')) {
        clearTimeout(holdTimer);
        reject(new Error(`hold smoke exited before passing (code ${code}, signal ${signal})\n${holdOutput}`));
      }
    });
  });
  try {
    await holdReady;
  } catch (error) {
    hold.kill('SIGKILL');
    await exitPromise.catch(() => {});
    throw error;
  }
  assert.equal(hold.kill('SIGKILL'), true, 'hold smoke process exited before SIGKILL');
  const [holdCode, holdSignal] = await exitPromise;
  assert.equal(holdSignal, 'SIGKILL', `expected SIGKILL, got code ${holdCode}, signal ${holdSignal}\n${holdOutput}`);

  const restarted = runWithEnv({
    ...env,
    MOSS_LEGACY_USER_DATA: restartLegacy,
    MOSS_MYGO_DATA_DIR: restartMygo,
    MOSS_MYGO_SMOKE_HOLD: '0',
  });
  assert.doesNotMatch(restarted, /Moss profile is already in use/i);
  assert.match(restarted, /desktop smoke passed/);

  const recoveredDb = openDatabase({ path: join(restartMygo, 'workspace.sqlite3') });
  try {
    const recovered = createSqliteWorkspace(recoveredDb);
    const recoveredTasks = recovered.client.snapshot().tasks.filter(item => item.title === 'WebView smoke task');
    assert.equal(recoveredTasks.length, 2, 'restart lost the first smoke run task');
  } finally {
    recoveredDb.close();
  }

  process.stdout.write('Packaged MyGo smoke and legacy profile upgrade passed.\n');
} finally {
  await rm(root, { recursive: true, force: true });
}
