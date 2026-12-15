'use strict';

const vscode = require('vscode');
const cp = require('child_process');
const fs = require('fs');
const path = require('path');

/**
 * Minimal, zero-dependency JSON-RPC 2.0 LSP client over stdio for `aionc lsp`.
 */
class AionLSPClient {
  constructor(output, diagCollection, statusBar) {
    this.output = output;
    this.diagCollection = diagCollection;
    this.statusBar = statusBar;
    this.proc = null;
    this.nextId = 1;
    this.pending = new Map();
    this.recvBuf = Buffer.alloc(0);
    this.ready = false;
    this.disposed = false;
    this.readyPromise = null;
    this.resolveReady = null;
    this.openDocs = new Map(); // uri -> { version, text }
    this.chItemMap = new WeakMap(); // vscode.CallHierarchyItem -> raw LSP item
  }

  traceLevel() {
    return vscode.workspace.getConfiguration('aion').get('trace.server', 'off');
  }

  log(msg) {
    this.output.appendLine(`[aion-lsp] ${msg}`);
  }

  findAioncPath(workspaceRoot) {
    const cfgPath = (vscode.workspace.getConfiguration('aion').get('aioncPath', '') || '').trim();
    if (cfgPath && fs.existsSync(cfgPath)) {
      return cfgPath;
    }

    const candidates = [];
    if (workspaceRoot) {
      candidates.push(path.join(workspaceRoot, 'bin', 'aionc'));
    }
    const activeDoc = vscode.window.activeTextEditor && vscode.window.activeTextEditor.document;
    if (activeDoc && activeDoc.uri.scheme === 'file') {
      let dir = path.dirname(activeDoc.uri.fsPath);
      for (let i = 0; i < 8; i++) {
        candidates.push(path.join(dir, 'bin', 'aionc'));
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
      }
    }
    for (const c of candidates) {
      try {
        fs.accessSync(c, fs.constants.X_OK);
        return c;
      } catch (_) {}
    }
    return 'aionc';
  }

  getWorkspaceRoot() {
    const folders = vscode.workspace.workspaceFolders;
    if (folders && folders.length > 0) {
      return folders[0].uri.fsPath;
    }
    const activeDoc = vscode.window.activeTextEditor && vscode.window.activeTextEditor.document;
    if (activeDoc && activeDoc.uri.scheme === 'file') {
      return path.dirname(activeDoc.uri.fsPath);
    }
    return process.cwd();
  }

  async start() {
    if (this.proc) {
      await this.stop();
    }
    this.disposed = false;
    this.ready = false;
    this.readyPromise = new Promise((resolve) => {
      this.resolveReady = resolve;
    });

    const rootDir = this.getWorkspaceRoot();
    const binPath = this.findAioncPath(rootDir);
    this.log(`Starting: ${binPath} lsp (cwd=${rootDir})`);
    this.statusBar.text = '$(sync~spin) Aion';
    this.statusBar.tooltip = `Starting Aion LSP (${binPath} lsp)...`;
    this.statusBar.show();

    try {
      this.proc = cp.spawn(binPath, ['lsp'], {
        cwd: rootDir,
        stdio: ['pipe', 'pipe', 'pipe'],
      });
    } catch (err) {
      this.log(`Failed to spawn ${binPath}: ${err.message}`);
      this.statusBar.text = '$(error) Aion';
      this.statusBar.tooltip = `Failed to start aionc lsp: ${err.message}`;
      return;
    }

    this.proc.stdout.on('data', (chunk) => this.onData(chunk));
    this.proc.stderr.on('data', (chunk) => {
      const txt = chunk.toString('utf8').trim();
      if (txt) this.log(`[stderr] ${txt}`);
    });
    this.proc.on('error', (err) => {
      this.log(`Process error: ${err.message}`);
      this.statusBar.text = '$(error) Aion';
      this.statusBar.tooltip = `aionc lsp error: ${err.message} (set aion.aioncPath or run 'make aionc')`;
      vscode.window.showWarningMessage(
        `Aion LSP could not start (${binPath}): ${err.message}. Build ./bin/aionc or set aion.aioncPath.`
      );
      this.rejectAll(err);
    });
    this.proc.on('exit', (code, signal) => {
      this.log(`Process exited (code=${code}, signal=${signal})`);
      this.ready = false;
      this.proc = null;
      this.rejectAll(new Error(`aionc lsp exited (${code}/${signal})`));
      if (!this.disposed) {
        this.statusBar.text = '$(warning) Aion (stopped)';
        this.statusBar.tooltip = 'Aion LSP stopped. Click to view logs or run "Aion: Restart Language Server".';
      }
    });

    const folders = (vscode.workspace.workspaceFolders || []).map((f) => ({
      uri: f.uri.toString(),
      name: f.name,
    }));

    try {
      const res = await this.sendRequestRaw('initialize', {
        processId: process.pid,
        rootUri: vscode.Uri.file(rootDir).toString(),
        rootPath: rootDir,
        workspaceFolders: folders,
        capabilities: {
          textDocument: {
            definition: { linkSupport: true },
            typeDefinition: { linkSupport: true },
            hover: { contentFormat: ['markdown', 'plaintext'] },
            documentSymbol: { hierarchicalDocumentSymbolSupport: true },
            rename: { prepareSupport: true },
          },
        },
      });
      this.sendNotification('initialized', {});
      this.ready = true;
      if (this.resolveReady) this.resolveReady(true);
      const serverName = (res && res.serverInfo && res.serverInfo.name) || 'aionc-lsp';
      this.log(`Initialized ${serverName}`);
      this.statusBar.text = '$(check) Aion';
      this.statusBar.tooltip = `Aion LSP active (${binPath} lsp)`;

      // Sync all currently open Aion documents
      for (const doc of vscode.workspace.textDocuments) {
        if (doc.languageId === 'aion') {
          this.didOpen(doc);
        }
      }
    } catch (err) {
      this.log(`Initialize failed: ${err.message}`);
      this.statusBar.text = '$(error) Aion';
      if (this.resolveReady) this.resolveReady(false);
    }
  }

  async stop() {
    this.disposed = true;
    this.ready = false;
    if (this.proc) {
      try {
        await Promise.race([
          this.sendRequestRaw('shutdown', null),
          new Promise((r) => setTimeout(r, 500)),
        ]);
        this.sendNotification('exit', null);
      } catch (_) {}
      try {
        this.proc.kill();
      } catch (_) {}
      this.proc = null;
    }
    this.rejectAll(new Error('LSP client stopped'));
    this.diagCollection.clear();
  }

  rejectAll(err) {
    for (const [, p] of this.pending) {
      p.reject(err);
    }
    this.pending.clear();
  }

  writeMessage(obj) {
    if (!this.proc || !this.proc.stdin || this.proc.stdin.destroyed) {
      return;
    }
    const json = JSON.stringify(obj);
    const body = Buffer.from(json, 'utf8');
    const header = Buffer.from(`Content-Length: ${body.length}\r\n\r\n`, 'ascii');
    if (this.traceLevel() === 'verbose') {
      this.log(`--> ${json}`);
    } else if (this.traceLevel() === 'messages' && obj.method) {
      this.log(`--> ${obj.method}${obj.id ? ` (#${obj.id})` : ''}`);
    }
    this.proc.stdin.write(Buffer.concat([header, body]));
  }

  sendNotification(method, params) {
    this.writeMessage({ jsonrpc: '2.0', method, params });
  }

  sendRequestRaw(method, params) {
    return new Promise((resolve, reject) => {
      if (!this.proc) {
        reject(new Error('LSP server not running'));
        return;
      }
      const id = this.nextId++;
      this.pending.set(id, { resolve, reject, method });
      this.writeMessage({ jsonrpc: '2.0', id, method, params });
    });
  }

  async sendRequest(method, params) {
    if (!this.ready && this.readyPromise) {
      await this.readyPromise;
    }
    if (!this.ready) return null;
    try {
      return await this.sendRequestRaw(method, params);
    } catch (err) {
      if (this.traceLevel() !== 'off') {
        this.log(`Request ${method} failed: ${err.message}`);
      }
      return null;
    }
  }

  onData(chunk) {
    this.recvBuf = Buffer.concat([this.recvBuf, chunk]);
    while (true) {
      const sepIdx = this.recvBuf.indexOf('\r\n\r\n');
      if (sepIdx < 0) return;
      const headerStr = this.recvBuf.slice(0, sepIdx).toString('ascii');
      const m = /content-length:\s*(\d+)/i.exec(headerStr);
      if (!m) {
        this.recvBuf = this.recvBuf.slice(sepIdx + 4);
        continue;
      }
      const len = parseInt(m[1], 10);
      const total = sepIdx + 4 + len;
      if (this.recvBuf.length < total) return;
      const bodyStr = this.recvBuf.slice(sepIdx + 4, total).toString('utf8');
      this.recvBuf = this.recvBuf.slice(total);

      if (this.traceLevel() === 'verbose') {
        this.log(`<-- ${bodyStr}`);
      }
      let msg;
      try {
        msg = JSON.parse(bodyStr);
      } catch (err) {
        this.log(`JSON parse error: ${err.message}`);
        continue;
      }
      this.handleMessage(msg);
    }
  }

  handleMessage(msg) {
    if (msg.id !== undefined && msg.id !== null && this.pending.has(msg.id)) {
      const entry = this.pending.get(msg.id);
      this.pending.delete(msg.id);
      if (this.traceLevel() === 'messages') {
        this.log(`<-- response #${msg.id} (${entry.method})`);
      }
      if (msg.error) {
        entry.reject(new Error(msg.error.message || 'LSP error'));
      } else {
        entry.resolve(msg.result);
      }
      return;
    }
    if (msg.method === 'textDocument/publishDiagnostics' && msg.params) {
      this.onPublishDiagnostics(msg.params);
    }
  }

  onPublishDiagnostics(params) {
    const enabled = vscode.workspace.getConfiguration('aion').get('diagnostics.enabled', true);
    const uri = vscode.Uri.parse(params.uri);
    if (!enabled) {
      this.diagCollection.delete(uri);
      return;
    }
    const diags = (params.diagnostics || []).map((d) => {
      const sev = Math.max(0, (d.severity || 1) - 1);
      const vd = new vscode.Diagnostic(toVscRange(d.range), d.message || '', sev);
      if (d.code) vd.code = d.code;
      if (d.source) vd.source = d.source;
      return vd;
    });
    this.diagCollection.set(uri, diags);
  }

  didOpen(doc) {
    if (!this.ready || doc.languageId !== 'aion') return;
    const uri = doc.uri.toString();
    this.openDocs.set(uri, doc.version);
    this.sendNotification('textDocument/didOpen', {
      textDocument: {
        uri,
        languageId: 'aion',
        version: doc.version,
        text: doc.getText(),
      },
    });
  }

  didChange(doc) {
    if (!this.ready || doc.languageId !== 'aion') return;
    const uri = doc.uri.toString();
    if (!this.openDocs.has(uri)) {
      this.didOpen(doc);
      return;
    }
    this.openDocs.set(uri, doc.version);
    this.sendNotification('textDocument/didChange', {
      textDocument: { uri, version: doc.version },
      contentChanges: [{ text: doc.getText() }],
    });
  }

  didSave(doc) {
    if (!this.ready || doc.languageId !== 'aion') return;
    this.sendNotification('textDocument/didSave', {
      textDocument: { uri: doc.uri.toString() },
      text: doc.getText(),
    });
  }

  didClose(doc) {
    if (doc.languageId !== 'aion') return;
    const uri = doc.uri.toString();
    this.openDocs.delete(uri);
    this.diagCollection.delete(doc.uri);
    if (this.ready) {
      this.sendNotification('textDocument/didClose', {
        textDocument: { uri },
      });
    }
  }

  toVscCallHierarchyItem(raw) {
    const kind = Math.max(0, (raw.kind || 12) - 1);
    const item = new vscode.CallHierarchyItem(
      kind,
      raw.name || '',
      raw.detail || '',
      vscode.Uri.parse(raw.uri),
      toVscRange(raw.range),
      toVscRange(raw.selectionRange)
    );
    this.chItemMap.set(item, raw);
    item._lspRaw = raw;
    return item;
  }

  rawCallHierarchyItem(item) {
    return this.chItemMap.get(item) || item._lspRaw || {
      name: item.name,
      kind: item.kind + 1,
      detail: item.detail,
      uri: item.uri.toString(),
      range: toLspRange(item.range),
      selectionRange: toLspRange(item.selectionRange),
    };
  }
}

// LSP <-> VS Code type converters

function toVscRange(r) {
  if (!r || !r.start || !r.end) {
    return new vscode.Range(0, 0, 0, 0);
  }
  return new vscode.Range(
    new vscode.Position(r.start.line, r.start.character),
    new vscode.Position(r.end.line, r.end.character)
  );
}

function toLspRange(r) {
  return {
    start: { line: r.start.line, character: r.start.character },
    end: { line: r.end.line, character: r.end.character },
  };
}

function toLspPos(p) {
  return { line: p.line, character: p.character };
}

function toVscLocation(loc) {
  return new vscode.Location(vscode.Uri.parse(loc.uri), toVscRange(loc.range));
}

function toVscLocationLinks(res) {
  if (!res) return null;
  const arr = Array.isArray(res) ? res : [res];
  return arr
    .filter(Boolean)
    .map((item) => {
      if (item.targetUri) {
        return {
          originSelectionRange: item.originSelectionRange ? toVscRange(item.originSelectionRange) : undefined,
          targetUri: vscode.Uri.parse(item.targetUri),
          targetRange: toVscRange(item.targetRange),
          targetSelectionRange: toVscRange(item.targetSelectionRange || item.targetRange),
        };
      }
      return toVscLocation(item);
    });
}

function toVscDocSymbol(s) {
  const kind = Math.max(0, (s.kind || 12) - 1);
  const sym = new vscode.DocumentSymbol(
    s.name || '',
    s.detail || '',
    kind,
    toVscRange(s.range),
    toVscRange(s.selectionRange || s.range)
  );
  if (Array.isArray(s.children) && s.children.length > 0) {
    sym.children = s.children.map(toVscDocSymbol);
  }
  return sym;
}

let client = null;

async function activate(context) {
  const output = vscode.window.createOutputChannel('Aion Language Server');
  const diagCollection = vscode.languages.createDiagnosticCollection('aion');
  const statusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
  statusBar.command = 'aion.showOutput';

  client = new AionLSPClient(output, diagCollection, statusBar);
  context.subscriptions.push(output, diagCollection, statusBar);

  const selector = [{ scheme: 'file', language: 'aion' }];

  const runViperCommand = async (cmdName, args, label) => {
    const prevText = statusBar.text;
    const prevTip = statusBar.tooltip;
    statusBar.text = `$(sync~spin) Viper: ${label}...`;
    statusBar.tooltip = `Running native Aion Viper verification (${label})`;
    output.appendLine(`[aion-viper] Starting ${cmdName} (${label})...`);
    try {
      const res = await client.sendRequest('workspace/executeCommand', {
        command: cmdName,
        arguments: args,
      });
      if (!res) {
        statusBar.text = '$(error) Viper: unavailable';
        vscode.window.showErrorMessage('Aion Viper verification failed: LSP server did not respond.');
        return;
      }
      if (res.ok) {
        const fns = Array.isArray(res.verified_fns) ? res.verified_fns.join(', ') : label;
        statusBar.text = `$(pass) Viper: verified`;
        statusBar.tooltip = `Verified (${res.backend || 'silicon'}): ${fns}`;
        output.appendLine(`[aion-viper] VERIFIED (${res.backend || 'silicon'}): ${fns}`);
        vscode.window.setStatusBarMessage(`Aion Viper verified: ${fns}`, 4000);
      } else {
        const code = res.error_code || 'E311_VIPER_FAILED';
        statusBar.text = `$(error) Viper: ${res.verdict || 'failed'}`;
        statusBar.tooltip = `${code}: ${res.message || ''}`;
        output.appendLine(`[aion-viper] FAILED [${code}]: ${res.message || res.error || ''}`);
        if (Array.isArray(res.diagnostics)) {
          for (const d of res.diagnostics) {
            const line1 = d.range && d.range.start ? d.range.start.line + 1 : 1;
            output.appendLine(`  line ${line1}: ${d.message || ''}`);
          }
        }
        output.show(true);
        vscode.window.showWarningMessage(`Aion Viper (${label}): ${code} — see Output / Problems for counterexample.`);
      }
    } catch (err) {
      statusBar.text = prevText;
      statusBar.tooltip = prevTip;
      output.appendLine(`[aion-viper] Error: ${err.message}`);
      vscode.window.showErrorMessage(`Aion Viper error: ${err.message}`);
    }
  };

  // Commands
  context.subscriptions.push(
    vscode.commands.registerCommand('aion.restartServer', async () => {
      output.appendLine('[aion-lsp] Restarting language server...');
      await client.start();
    }),
    vscode.commands.registerCommand('aion.showOutput', () => {
      output.show(true);
    }),
    vscode.commands.registerCommand('aion.viperVerifyFn', async (uriStr, fnName) => {
      const editor = vscode.window.activeTextEditor;
      const targetUri = uriStr || (editor && editor.document.uri.toString());
      if (!targetUri) return;
      const targetFn = fnName || '';
      if (!targetFn) {
        await runViperCommand('aion.viperVerifyFile', [targetUri], path.basename(targetUri));
        return;
      }
      await runViperCommand('aion.viperVerifyFn', [targetUri, targetFn], targetFn);
    }),
    vscode.commands.registerCommand('aion.viperVerifyFile', async (uriArg) => {
      const editor = vscode.window.activeTextEditor;
      const targetUri = (uriArg && uriArg.toString ? uriArg.toString() : uriArg) || (editor && editor.document.uri.toString());
      if (!targetUri) return;
      await runViperCommand('aion.viperVerifyFile', [targetUri], path.basename(targetUri));
    }),
    vscode.commands.registerCommand('aion.viperAssistFn', async (uriStr, fnName, mutateSuggest) => {
      const editor = vscode.window.activeTextEditor;
      const targetUri = uriStr || (editor && editor.document.uri.toString());
      if (!targetUri) return;
      const label = fnName || path.basename(targetUri);
      output.appendLine(`[aion-viper] Synthesizing proofs for ${label}...`);
      output.show(true);
      try {
        const res = await client.sendRequest('workspace/executeCommand', {
          command: 'aion.viperAssistFn',
          arguments: [targetUri, fnName || '', !!mutateSuggest],
        });
        if (res && res.patched_source && res.unified_diff) {
          const uri = vscode.Uri.parse(targetUri);
          const doc = await vscode.workspace.openTextDocument(uri);
          const fullRange = new vscode.Range(
            doc.positionAt(0),
            doc.positionAt(doc.getText().length)
          );
          const edit = new vscode.WorkspaceEdit();
          edit.replace(uri, fullRange, res.patched_source);
          await vscode.workspace.applyEdit(edit);
          output.appendLine(`[aion-viper] Applied synthesized proofs (${res.elapsed_ms || 0}ms, verified=${!!res.verified_after}):\n${res.unified_diff}`);
          vscode.window.showInformationMessage(`Aion Prove-Assist (${label}): synthesized & applied verified contracts.`);
        } else {
          output.appendLine(`[aion-viper] No additional verified invariants/ensures suggested for ${label}.`);
          vscode.window.showInformationMessage(`Aion Prove-Assist (${label}): no changes needed.`);
        }
      } catch (err) {
        output.appendLine(`[aion-viper] Assist error: ${err.message}`);
        vscode.window.showErrorMessage(`Aion Prove-Assist error: ${err.message}`);
      }
    }),
    vscode.commands.registerCommand('aion.viperDoctor', async () => {
      const rootDir = client.getWorkspaceRoot();
      const binPath = client.findAioncPath(rootDir);
      output.appendLine(`[aion-viper] Running: ${binPath} viper-doctor`);
      output.show(true);
      cp.execFile(binPath, ['viper-doctor'], { cwd: rootDir }, (err, stdout, stderr) => {
        if (stdout) output.appendLine(stdout.trimEnd());
        if (stderr) output.appendLine(stderr.trimEnd());
        if (err && !stdout) output.appendLine(`[aion-viper] viper-doctor error: ${err.message}`);
      });
    })
  );

  // Document sync events (with lightweight debounce on rapid typing)
  const changeTimers = new Map();
  context.subscriptions.push(
    vscode.workspace.onDidOpenTextDocument((doc) => client.didOpen(doc)),
    vscode.workspace.onDidChangeTextDocument((ev) => {
      if (ev.document.languageId !== 'aion') return;
      const key = ev.document.uri.toString();
      if (changeTimers.has(key)) clearTimeout(changeTimers.get(key));
      changeTimers.set(
        key,
        setTimeout(() => {
          changeTimers.delete(key);
          client.didChange(ev.document);
        }, 60)
      );
    }),
    vscode.workspace.onDidSaveTextDocument((doc) => {
      const key = doc.uri.toString();
      if (changeTimers.has(key)) {
        clearTimeout(changeTimers.get(key));
        changeTimers.delete(key);
      }
      client.didSave(doc);
    }),
    vscode.workspace.onDidCloseTextDocument((doc) => client.didClose(doc))
  );

  // Watch external changes to `.ao` files
  const watcher = vscode.workspace.createFileSystemWatcher('**/*.ao');
  const sendWatch = (uri, type) => {
    if (!client || !client.ready) return;
    client.sendNotification('workspace/didChangeWatchedFiles', {
      changes: [{ uri: uri.toString(), type }],
    });
  };
  watcher.onDidCreate((u) => sendWatch(u, 1));
  watcher.onDidChange((u) => sendWatch(u, 2));
  watcher.onDidDelete((u) => sendWatch(u, 3));
  context.subscriptions.push(watcher);

  // 1. Go to Definition (Cmd+Click / F12 -> jump in; Ctrl+- -> jump back!)
  context.subscriptions.push(
    vscode.languages.registerDefinitionProvider(selector, {
      async provideDefinition(doc, pos) {
        const res = await client.sendRequest('textDocument/definition', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        return toVscLocationLinks(res);
      },
    })
  );

  // 2. Go to Type Definition
  context.subscriptions.push(
    vscode.languages.registerTypeDefinitionProvider(selector, {
      async provideTypeDefinition(doc, pos) {
        const res = await client.sendRequest('textDocument/typeDefinition', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        return toVscLocationLinks(res);
      },
    })
  );

  // 3. Go to Implementation (Cmd+F12)
  context.subscriptions.push(
    vscode.languages.registerImplementationProvider(selector, {
      async provideImplementation(doc, pos) {
        const res = await client.sendRequest('textDocument/implementation', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        if (!Array.isArray(res)) return null;
        return res.map(toVscLocation);
      },
    })
  );

  // 4. Find All References (Shift+F12 -> jump back to all callers/usages!)
  context.subscriptions.push(
    vscode.languages.registerReferenceProvider(selector, {
      async provideReferences(doc, pos, ctx) {
        const res = await client.sendRequest('textDocument/references', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
          context: { includeDeclaration: !!ctx.includeDeclaration },
        });
        if (!Array.isArray(res)) return [];
        return res.map(toVscLocation);
      },
    })
  );

  // 5. Call Hierarchy (Option+Shift+H -> incoming & outgoing call trees!)
  context.subscriptions.push(
    vscode.languages.registerCallHierarchyProvider(selector, {
      async prepareCallHierarchy(doc, pos) {
        const res = await client.sendRequest('textDocument/prepareCallHierarchy', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        if (!Array.isArray(res) || res.length === 0) return null;
        return res.map((it) => client.toVscCallHierarchyItem(it));
      },
      async provideCallHierarchyIncomingCalls(item) {
        const res = await client.sendRequest('callHierarchy/incomingCalls', {
          item: client.rawCallHierarchyItem(item),
        });
        if (!Array.isArray(res)) return [];
        return res.map(
          (c) =>
            new vscode.CallHierarchyIncomingCall(
              client.toVscCallHierarchyItem(c.from),
              (c.fromRanges || []).map(toVscRange)
            )
        );
      },
      async provideCallHierarchyOutgoingCalls(item) {
        const res = await client.sendRequest('callHierarchy/outgoingCalls', {
          item: client.rawCallHierarchyItem(item),
        });
        if (!Array.isArray(res)) return [];
        return res.map(
          (c) =>
            new vscode.CallHierarchyOutgoingCall(
              client.toVscCallHierarchyItem(c.to),
              (c.fromRanges || []).map(toVscRange)
            )
        );
      },
    })
  );

  // 6. Hover (signatures, mut/move modes, contracts, struct fields, doc comments)
  context.subscriptions.push(
    vscode.languages.registerHoverProvider(selector, {
      async provideHover(doc, pos) {
        const res = await client.sendRequest('textDocument/hover', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        if (!res || !res.contents) return null;
        const val = typeof res.contents === 'string' ? res.contents : res.contents.value || '';
        const md = new vscode.MarkdownString(val);
        md.isTrusted = true;
        return new vscode.Hover(md, res.range ? toVscRange(res.range) : undefined);
      },
    })
  );

  // 7. Document Symbols (Cmd+Shift+O Outline & Breadcrumbs)
  context.subscriptions.push(
    vscode.languages.registerDocumentSymbolProvider(selector, {
      async provideDocumentSymbols(doc) {
        const res = await client.sendRequest('textDocument/documentSymbol', {
          textDocument: { uri: doc.uri.toString() },
        });
        if (!Array.isArray(res)) return [];
        return res.map(toVscDocSymbol);
      },
    })
  );

  // 8. Workspace Symbols (Cmd+T Go to Symbol in Workspace)
  context.subscriptions.push(
    vscode.languages.registerWorkspaceSymbolProvider({
      async provideWorkspaceSymbols(query) {
        const res = await client.sendRequest('workspace/symbol', { query: query || '' });
        if (!Array.isArray(res)) return [];
        return res.map(
          (s) =>
            new vscode.SymbolInformation(
              s.name || '',
              Math.max(0, (s.kind || 12) - 1),
              s.containerName || '',
              toVscLocation(s.location)
            )
        );
      },
    })
  );

  // 9. Document Highlights
  context.subscriptions.push(
    vscode.languages.registerDocumentHighlightProvider(selector, {
      async provideDocumentHighlights(doc, pos) {
        const res = await client.sendRequest('textDocument/documentHighlight', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        if (!Array.isArray(res)) return [];
        return res.map(
          (h) => new vscode.DocumentHighlight(toVscRange(h.range), Math.max(0, (h.kind || 1) - 1))
        );
      },
    })
  );

  // 10. Completion (triggered on `.`)
  context.subscriptions.push(
    vscode.languages.registerCompletionItemProvider(
      selector,
      {
        async provideCompletionItems(doc, pos) {
          // Ensure latest unsaved buffer is synced before completion
          client.didChange(doc);
          const res = await client.sendRequest('textDocument/completion', {
            textDocument: { uri: doc.uri.toString() },
            position: toLspPos(pos),
          });
          if (!res) return [];
          const list = Array.isArray(res) ? res : res.items || [];
          return list.map((it) => {
            const kind = it.kind ? Math.max(0, it.kind - 1) : vscode.CompletionItemKind.Text;
            const ci = new vscode.CompletionItem(it.label, kind);
            if (it.detail) ci.detail = it.detail;
            if (it.sortText) ci.sortText = it.sortText;
            if (it.documentation) {
              const val = typeof it.documentation === 'string' ? it.documentation : it.documentation.value;
              if (val) ci.documentation = new vscode.MarkdownString(val);
            }
            return ci;
          });
        },
      },
      '.'
    )
  );

  // 11. Signature Help (triggered on `(` and `,`)
  context.subscriptions.push(
    vscode.languages.registerSignatureHelpProvider(
      selector,
      {
        async provideSignatureHelp(doc, pos) {
          client.didChange(doc);
          const res = await client.sendRequest('textDocument/signatureHelp', {
            textDocument: { uri: doc.uri.toString() },
            position: toLspPos(pos),
          });
          if (!res || !Array.isArray(res.signatures) || res.signatures.length === 0) return null;
          const sh = new vscode.SignatureHelp();
          sh.activeSignature = res.activeSignature || 0;
          sh.activeParameter = res.activeParameter || 0;
          sh.signatures = res.signatures.map((sig) => {
            const docVal = sig.documentation
              ? new vscode.MarkdownString(
                  typeof sig.documentation === 'string' ? sig.documentation : sig.documentation.value
                )
              : undefined;
            const si = new vscode.SignatureInformation(sig.label, docVal);
            si.parameters = (sig.parameters || []).map((p) => new vscode.ParameterInformation(p.label));
            return si;
          });
          return sh;
        },
      },
      '(',
      ','
    )
  );

  // 12. Inlay Hints (inferred types on `:=`)
  context.subscriptions.push(
    vscode.languages.registerInlayHintsProvider(selector, {
      async provideInlayHints(doc, range) {
        const enabled = vscode.workspace.getConfiguration('aion').get('inlayHints.enabled', true);
        if (!enabled) return [];
        const res = await client.sendRequest('textDocument/inlayHint', {
          textDocument: { uri: doc.uri.toString() },
          range: toLspRange(range),
        });
        if (!Array.isArray(res)) return [];
        return res.map((h) => {
          const hint = new vscode.InlayHint(
            new vscode.Position(h.position.line, h.position.character),
            h.label,
            h.kind === 2 ? vscode.InlayHintKind.Parameter : vscode.InlayHintKind.Type
          );
          hint.paddingLeft = !!h.paddingLeft;
          hint.paddingRight = !!h.paddingRight;
          return hint;
        });
      },
    })
  );

  // 13. Rename (F2)
  context.subscriptions.push(
    vscode.languages.registerRenameProvider(selector, {
      async prepareRename(doc, pos) {
        const res = await client.sendRequest('textDocument/prepareRename', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
        });
        if (!res || !res.range) {
          throw new Error('Cannot rename this symbol');
        }
        return { range: toVscRange(res.range), placeholder: res.placeholder };
      },
      async provideRenameEdits(doc, pos, newName) {
        const res = await client.sendRequest('textDocument/rename', {
          textDocument: { uri: doc.uri.toString() },
          position: toLspPos(pos),
          newName,
        });
        if (!res || !res.changes) return null;
        const edit = new vscode.WorkspaceEdit();
        for (const [uriStr, edits] of Object.entries(res.changes)) {
          const uri = vscode.Uri.parse(uriStr);
          for (const e of edits) {
            edit.replace(uri, toVscRange(e.range), e.newText);
          }
        }
        return edit;
      },
    })
  );

  // 14. Folding Ranges
  context.subscriptions.push(
    vscode.languages.registerFoldingRangeProvider(selector, {
      async provideFoldingRanges(doc) {
        const res = await client.sendRequest('textDocument/foldingRange', {
          textDocument: { uri: doc.uri.toString() },
        });
        if (!Array.isArray(res)) return [];
        return res.map((f) => {
          let kind;
          if (f.kind === 'comment') kind = vscode.FoldingRangeKind.Comment;
          else if (f.kind === 'imports') kind = vscode.FoldingRangeKind.Imports;
          else if (f.kind === 'region') kind = vscode.FoldingRangeKind.Region;
          return new vscode.FoldingRange(f.startLine, f.endLine, kind);
        });
      },
    })
  );

  // 15. Native Viper Verification CodeLens (`Verify with Viper`)
  context.subscriptions.push(
    vscode.languages.registerCodeLensProvider(selector, {
      async provideCodeLenses(doc) {
        const enabled = vscode.workspace.getConfiguration('aion').get('viper.codeLens.enabled', true);
        if (!enabled) return [];
        const res = await client.sendRequest('textDocument/codeLens', {
          textDocument: { uri: doc.uri.toString() },
        });
        if (!Array.isArray(res)) return [];
        return res
          .filter((l) => l && l.range && l.command)
          .map((l) => {
            const cmd = {
              title: `$(shield) ${l.command.title || 'Verify with Viper'}`,
              command: l.command.command,
              arguments: l.command.arguments || [],
            };
            return new vscode.CodeLens(toVscRange(l.range), cmd);
          });
      },
    })
  );

  // 16. Viper Proof-Assist Quick-Fix CodeActions (`Synthesize Viper loop invariants`)
  context.subscriptions.push(
    vscode.languages.registerCodeActionsProvider(selector, {
      async provideCodeActions(doc, range) {
        const res = await client.sendRequest('textDocument/codeAction', {
          textDocument: { uri: doc.uri.toString() },
          range: {
            start: toLspPos(range.start),
            end: toLspPos(range.end),
          },
          context: { diagnostics: [] },
        });
        if (!Array.isArray(res)) return [];
        return res
          .filter((a) => a && a.title && a.command)
          .map((a) => {
            const act = new vscode.CodeAction(a.title, vscode.CodeActionKind.QuickFix);
            act.command = {
              title: a.command.title || a.title,
              command: a.command.command,
              arguments: a.command.arguments || [],
            };
            return act;
          });
      },
    })
  );

  await client.start();
}

async function deactivate() {
  if (client) {
    await client.stop();
    client = null;
  }
}

module.exports = { activate, deactivate };
