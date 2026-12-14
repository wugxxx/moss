(() => {
  const runtime = window.mygo;
  if (!runtime || window.mossDesktop) return;

  const call = (method, ...args) => runtime.call(method, ...args);
  const subscribe = (name, callback) => runtime.on(name, callback);
  const request = async (method, params = null) => {
    const response = await call('WorkspaceBridge.Request', method, params);
    if (!response.ok) throw new Error(response.error.message);
    return response.result;
  };
  const snapshot = async () => (await request('snapshot')).snapshot;
  const updateStatus = async (taskId, undo) => {
    const state = await snapshot();
    const task = state.tasks.find(item => item.id === taskId);
    if (!task || (task.status === 'done') !== undo) return false;
    const previous = task.prevStatus && task.prevStatus !== 'done' ? task.prevStatus : 'todo';
    const status = undo ? previous : 'done';
    const { result } = await request('execute', {
      workspaceId: 'local',
      deviceId: 'desktop',
      actorId: state.me,
      clientCommandId: crypto.randomUUID(),
      createdAt: new Date().toISOString(),
      entityId: taskId,
      baseRevision: task.revision ?? null,
      type: 'task.patch',
      payload: { patch: { status } },
    });
    return result.ok;
  };
  const attachmentCall = (method, ...args) => call('AttachmentStore.' + method, ...args);
  const chunkSize = 256 * 1024;
  const encode = bytes => {
    let binary = '';
    for (let offset = 0; offset < bytes.length; offset += 8192) {
      binary += String.fromCharCode(...bytes.subarray(offset, offset + 8192));
    }
    return btoa(binary);
  };
  const attachments = Object.freeze({
    async save({ name, contentType, bytes }) {
      if (!(bytes instanceof Uint8Array) || !bytes.length || bytes.length > 250 * 1024 * 1024) {
        throw new Error('Invalid attachment size');
      }
      const id = await attachmentCall('BeginUpload');
      try {
        for (let offset = 0; offset < bytes.length; offset += chunkSize) {
          await attachmentCall('AppendUpload', id, encode(bytes.subarray(offset, offset + chunkSize)));
        }
        return await attachmentCall('FinishUpload', id, name, contentType ?? '');
      } catch (error) {
        await attachmentCall('AbortUpload', id).catch(() => {});
        throw error;
      }
    },
    async read(key) {
      const chunks = [];
      let size = 0;
      while (true) {
        const encoded = await attachmentCall('Read', key, size);
        const chunk = Uint8Array.from(atob(encoded), character => character.charCodeAt(0));
        chunks.push(chunk);
        size += chunk.length;
        if (chunk.length < chunkSize) break;
      }
      const bytes = new Uint8Array(size);
      let offset = 0;
      for (const chunk of chunks) {
        bytes.set(chunk, offset);
        offset += chunk.length;
      }
      return bytes;
    },
    copy: (key, type) => attachmentCall('Copy', key, type ?? ''),
    open: key => attachmentCall('Open', key),
    reveal: key => attachmentCall('Reveal', key),
    remove: key => attachmentCall('Remove', key),
    cleanup: keys => attachmentCall('Cleanup', [...keys]),
  });

  const bridge = Object.freeze({
    runtime: 'mygo',
    saveDeviceState: json => {
      void call('DevicePreferences.Save', json).catch(error => console.warn('Failed to save device preferences', error));
    },
    platform: runtime.platform,
    snapshot,
    replaceSnapshot: async value => (await request('replaceSnapshot', value)).snapshot,
    query: query => request('query', query),
    execute: async command => (await request('execute', command)).result,
    executeBatch: async commands => (await request('executeBatch', commands)).results,
    sync: async () => (await request('sync')).syncStatus,
    retryFailed: async () => (await request('retryFailed')).syncStatus,
    getSyncStatus: () => request('getSyncStatus'),
    onChanged: callback => subscribe('workspace:changed', event => callback(event.state.syncStatus)),
    openTask: taskId => call('Host.OpenTask', taskId),
    openApp: () => call('Host.OpenApp'),
    completeTask: taskId => updateStatus(taskId, false),
    undoCompleteTask: taskId => updateStatus(taskId, true),
    resizeTray: height => {
      void call('Host.ResizeTray', height);
    },
    hideTray: () => {
      void call('Host.HideTray');
    },
    onOpenTask: callback => subscribe('host:openTask', callback),
    onNavigate: callback => subscribe('host:navigate', callback),
    onNewTask: callback => subscribe('host:newTask', callback),
    onQuickSearch: callback => subscribe('host:quickSearch', callback),
    onTrayRefresh: callback => subscribe('host:trayRefresh', callback),
    attachments,
  });

  Object.defineProperty(window, 'mossDesktop', {
    value: bridge,
    writable: false,
    configurable: false,
  });
})();
