// Adapt upstream and both versions of the team invite prompt. A terminal
// on Windows needs an installed copy, even when the browser is on a different PC.
const fs = require('node:fs')
const path = require('node:path')
const vm = require('node:vm')
const assert = require('node:assert/strict')
const dir = process.argv[2]
const version = fs.readFileSync(path.join(__dirname, 'VERSION'), 'utf8').trim()
assert.match(version, /^\d+\.\d+\.\d+\+mpakfm\.\d+(?:\.\d+)?$/)
const oldIntro = "Install Aboard with curl -fsSL https://comeaboard.dev/install | sh. If aboard version is older than 0.1.4 and is not a +dev build, run aboard upgrade first. Run aboard skill, then run "
const teamIntro = "Install or update the team client even if aboard is installed. Run curl -fsS https://aboard.mpakfm.ru/install | sh. Use $HOME/.local/bin first in PATH and check aboard --version for +mpakfm. Stop if installation failed. Run aboard skill, then run "
const install = "curl -fsS https://aboard.mpakfm.ru/install | sh"
const terminal = install + ' && export PATH="$HOME/.local/bin:$PATH" && aboard --version | grep -F "+mpakfm." && '
const help = {
  ru: [
    'Агент установит aboard при необходимости',
    'Агент поможет установить или обновить клиент команды',
    'Для Windows x64 возьми проверенный ZIP команды и запусти install-windows.ps1 в PowerShell. Используй ABOARD_INSTALL_DIR, если задан, иначе %LOCALAPPDATA%\\Programs\\Aboard\\bin. До передачи ссылки проверь абсолютный путь и версию aboard ' + version + '. Спроси разрешение перед изменением настроек. Для Codex согласуй init в одной области и доверие к хукам отдельно. Вернись в этот же чат. На Linux и macOS выполни ' + install + ' и добавь $HOME/.local/bin в начало PATH. Проверь aboard --version и отметку +mpakfm. При ошибке или несовпадении остановись. Выполни aboard skill, затем '
  ],
  en: [
    'It installs aboard if needed',
    'It helps install or update the team client',
    "On Windows x64, use the team's verified offline ZIP and install-windows.ps1 in PowerShell. " +
      "Use ABOARD_INSTALL_DIR if set, otherwise %LOCALAPPDATA%\\Programs\\Aboard\\bin. Verify the absolute path and aboard " + version + " before passing the link. " +
      "Ask before changing settings. For Codex, review init for one scope and approve hooks separately. Reopen this same chat. " +
      "On Linux and macOS, run " + install + " and put $HOME/.local/bin first in PATH. " +
      "Check aboard --version for +mpakfm. Stop on failure or a mismatch. Run aboard skill, then run "
  ]
}

const windows = fs.readFileSync(path.join(__dirname, 'windows-invite.ps1.in'), 'utf8')
  .trim().replace('@VERSION@', version).split(/\r?\n/).join('; ') + ' '
const terminalCommand = "(typeof navigator!=='undefined'&&/Windows/i.test(navigator.userAgent)?" +
  JSON.stringify(windows) + "+\"'\"+t.replaceAll(\"'\",\"''\")+\"'\":`" + terminal + "aboard setup '${t}'`)"

function once(text, key, value) {
  assert.equal(text.split(key).length, 2, 'Expected one ' + key)
  return text.replace(key, () => value)
}

const output = {}
for (const [lang, [before, after, replacement]] of Object.entries(help)) {
  const name = path.join(dir, lang + '.js')
  let js = fs.readFileSync(name, 'utf8')
  const sources = [oldIntro, teamIntro, help.en[2]]
  const prompt = sources.reduce((expr, intro) =>
    expr + '?.replace(' + JSON.stringify(intro) + ',' + JSON.stringify(replacement) + ')', 'e.prompt')
  js = once(js, 'let n=e.prompt,[r,a]', 'let n=' + prompt + ',[r,a]')
  js = once(js, 'command:e.prompt,copyLabel:', 'command:' + prompt + ',copyLabel:')
  js = once(js, "command:`aboard setup '${t}'`", 'command:' + terminalCommand)
  js = once(js, before, after)
  new vm.Script(js)
  const t = "https://aboard.mpakfm.ru/join#example"
  const setup = 'aboard setup ' + t + ' --handle test.'
  const render = value => vm.runInNewContext(prompt, {e:{prompt:value}})
  for (const intro of sources) assert.equal(render(intro + setup), replacement + setup)
  const command = userAgent => vm.runInNewContext(terminalCommand, {navigator:{userAgent}, t})
  assert.equal(command('Windows NT 10.0'), windows + "'" + t + "'")
  assert.equal(command('Linux'), terminal + "aboard setup '" + t + "'")
  const quoted = vm.runInNewContext(terminalCommand, {navigator:{userAgent:'Windows'}, t:"a'b"})
  assert.ok(quoted.endsWith(" setup 'a''b'"))
  assert.equal(render(replacement + setup), replacement + setup)
  assert.equal(render(undefined), undefined)
  output[name] = js
}
for (const [name, js] of Object.entries(output)) fs.writeFileSync(name, js)
