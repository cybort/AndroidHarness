const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const vm = require('node:vm');
const tick = () => new Promise(resolve => setImmediate(resolve));

function element() {
  return {
    value: '', children: [], classList: {toggle() {}, remove() {}},
    before() {}, addEventListener() {}, setAttribute() {},
    append(...nodes) { this.children.push(...nodes); },
    replaceChildren(...nodes) { this.children = nodes; },
    click() { if (!this.disabled) return this.onclick(); },
  };
}

async function start() {
  const controls = {};
  const get = id => controls[id] ??= element();
  const sessions = ['A', 'B'].map(id => ({id, title: id, agent: 'local', events: []}));
  const prompts = [], loads = [];
  const response = data => ({ok: true, json: async () => data});
  const window = {};
  vm.runInNewContext(readFileSync(__dirname + '/web/app.js', 'utf8'), {
    window, location: {hash: ''}, sessionStorage: {getItem() {}},
    document: {createElement: element, getElementById: get},
    AbortController, setInterval() {},
    async fetch(url, options) {
      if (url === '/api/state') return response({sessions, tools: [], config: {}});
      if (url.startsWith('/api/events')) return new Promise(() => {});
      if (url === '/api/prompt') {
        prompts.push(JSON.parse(options.body));
        return response({});
      }
      const session = sessions.find(s => url === '/api/session?id=' + s.id);
      assert.ok(session, url);
      return new Promise(resolve => loads.push(() => resolve(response(session))));
    },
  });
  await tick();
  loads.shift()();
  await tick();
  assert.equal(window.keelUI.getSession().id, 'A');
  controls.prompt.value = 'unsent draft';
  return {controls, loads, prompts, selected: window.keelUI.getSession};
}

test('a pending switch blocks sends and preserves the draft for B', async () => {
  const {controls, loads, prompts, selected} = await start();
  controls.sessions.children[1].click();
  await tick();
  controls.prompt.onkeydown({key: 'Enter', ctrlKey: true, preventDefault() {}});
  controls.send.click();
  assert.deepEqual(prompts, []);
  assert.equal(selected(), null);
  assert.equal(controls.title.textContent, 'B');
  assert.equal(controls.sessions.children[1].className, 'active');
  for (const id of ['send','runTool','rename','delete','forkSession','takeoverSession','cancel','terminalBtn']) {
    assert.equal(controls[id].disabled, true, id);
  }
  loads.shift()();
  await tick();
  assert.equal(selected().id, 'B');
  assert.equal(controls.prompt.value, 'unsent draft');
  controls.send.click();
  await tick();
  assert.deepEqual(prompts.map(p => [p.id, p.prompt]), [['B', 'unsent draft']]);
  assert.equal(controls.prompt.value, '');
});

test('returning to A wins even when B finishes last', async () => {
  const {controls, loads, prompts, selected} = await start();
  controls.sessions.children[1].click();
  await tick();
  controls.sessions.children[0].click();
  await tick();
  assert.equal(controls.sessions.children[0].className, 'active');
  loads.pop()();
  await tick();
  assert.equal(selected().id, 'A');
  loads.pop()();
  await tick();
  assert.equal(controls.title.textContent, 'A');
  assert.equal(controls.sessions.children[0].className, 'active');
  controls.send.click();
  assert.deepEqual(prompts.map(p => [p.id, p.prompt]), [['A', 'unsent draft']]);
});
