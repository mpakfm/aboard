// Patch the two existing Pulsar overlays. The older server supplies the stock
// install prompt, including a suggestion to revert to an upstream release.
const fs = require('node:fs')
const path = require('node:path')
const vm = require('node:vm')
const assert = require('node:assert/strict')
const dir = process.argv[2]
const oldIntro = "Install Aboard with curl -fsSL https://comeaboard.dev/install | sh. If aboard version is older than 0.1.4 and is not a +dev build, run aboard upgrade first. Run aboard skill, then run "
const teamIntro = "Install or update the team client even if aboard is installed. Run curl -fsS https://aboard.mpakfm.ru/install | sh. Use $HOME/.local/bin first in PATH and check aboard --version for +mpakfm. Stop if installation failed. Run aboard skill, then run "
const install = "curl -fsS https://aboard.mpakfm.ru/install | sh"
const terminal = install + ' && export PATH="$HOME/.local/bin:$PATH" && aboard --version | grep -F "+mpakfm." && '
// No downloads or permission changes in the Windows terminal snippet.
// Quote the invitation as a PowerShell string literal.
const terminalCommand = "(typeof navigator!=='undefined'&&/Windows/i.test(navigator.userAgent)?"+
  JSON.stringify('& "$env:LOCALAPPDATA\\Programs\\Aboard\\bin\\aboard.exe" setup ') +
  "+\"'\"+t.replaceAll(\"'\",\"''\")+\"'\":`" + terminal + "aboard setup '${t}'`)"
const help = {
  ru: [
    'Агент установит aboard при необходимости',
    'Агент установит или обновит клиент команды',
    'На Windows x64 установи клиент из проверенного ZIP через install-windows.ps1 в PowerShell. Команда для Linux и macOS — ' + install + '. В этих двух системах добавь $HOME/.local/bin в начало PATH. На всех системах проверь aboard --version. Если установка не удалась или нет отметки +mpakfm, остановись. Выполни aboard skill, затем '
  ],
  en: [
    'It installs aboard if needed',
    'It installs or updates the team client',
    'On Windows x64 use install-windows.ps1 in PowerShell from the verified team ZIP. On Linux and macOS run ' + install + ' and put $HOME/.local/bin first in PATH. On all platforms check aboard --version. Stop if installation failed or +mpakfm is missing. Run aboard skill, then run '
  ]
}

function once(text, key, value) {
  assert.equal(text.split(key).length, 2, 'Expected one ' + key)
  return text.replace(key, () => value)
}

const output = {}
for (const [lang, [before, after, replacement]] of Object.entries(help)) {
  const name = path.join(dir, lang + '.js')
  let js = fs.readFileSync(name, 'utf8')
  const prompt = [oldIntro, teamIntro].reduce((expr, intro) =>
    expr + '?.replace(' + JSON.stringify(intro) + ',' + JSON.stringify(replacement) + ')', 'e.prompt')
  js = once(js, 'let n=e.prompt,[r,a]', 'let n=' + prompt + ',[r,a]')
  js = once(js, 'command:e.prompt,copyLabel:', 'command:' + prompt + ',copyLabel:')
  js = once(js, "command:`aboard setup '${t}'`", 'command:' + terminalCommand)
  js = once(js, before, after)
  new vm.Script(js)
  const setup = 'aboard setup https://aboard.mpakfm.ru/join#example --handle test.'
  const render = value => vm.runInNewContext(prompt, {e:{prompt:value}})
  assert.equal(render(oldIntro + setup), replacement + setup)
  assert.equal(render(teamIntro + setup), replacement + setup)
  assert.ok(render(teamIntro + setup).includes('install-windows.ps1'))
  const t = "https://aboard.mpakfm.ru/join#example"
  const command = userAgent => vm.runInNewContext(terminalCommand, {navigator:{userAgent}, t})
  assert.equal(command('Windows NT 10.0'), '& "$env:LOCALAPPDATA\\Programs\\Aboard\\bin\\aboard.exe" setup ' + "'" + t + "'")
  assert.equal(command('Linux'), terminal + "aboard setup '" + t + "'")
  const quoted = vm.runInNewContext(terminalCommand, {navigator:{userAgent:'Windows'}, t:"a'b"})
  assert.ok(quoted.endsWith(" setup 'a''b'"))
  assert.equal(render(replacement + setup), replacement + setup)
  assert.equal(render(undefined), undefined)
  output[name] = js
}
for (const [name, js] of Object.entries(output)) fs.writeFileSync(name, js)
