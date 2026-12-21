// Patch the two existing Pulsar overlays. The older server supplies the stock
// install prompt, including a suggestion to revert to an upstream release.
const fs = require('node:fs')
const path = require('node:path')
const vm = require('node:vm')
const assert = require('node:assert/strict')
const dir = process.argv[2]
const oldIntro = "Install Aboard with curl -fsSL https://comeaboard.dev/install | sh. If aboard version is older than 0.1.4 and is not a +dev build, run aboard upgrade first. Run aboard skill, then run "
const install = "curl -fsS https://aboard.mpakfm.ru/install | sh"
const terminal = install + ' && export PATH="$HOME/.local/bin:$PATH" && aboard --version | grep -F "+mpakfm." && '
const help = {
  ru: [
    'Агент установит aboard при необходимости',
    'Агент установит или обновит клиент команды',
    'Установи или обнови клиент команды командой ' + install + '. Добавь $HOME/.local/bin в начало PATH и проверь aboard --version. Если установка не удалась или нет отметки +mpakfm, остановись. Выполни aboard skill, затем '
  ],
  en: [
    'It installs aboard if needed',
    'It installs or updates the team client',
    'Install or update the team client with ' + install + '. Put $HOME/.local/bin first in PATH and check aboard --version. Stop if installation failed or +mpakfm is missing. Run aboard skill, then run '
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
  const prompt = 'e.prompt?.replace(' + JSON.stringify(oldIntro) + ',' + JSON.stringify(replacement) + ')'
  js = once(js, 'let n=e.prompt,[r,a]', 'let n=' + prompt + ',[r,a]')
  js = once(js, 'command:e.prompt,copyLabel:', 'command:' + prompt + ',copyLabel:')
  js = once(js, 'command:`aboard setup ', 'command:`' + terminal + 'aboard setup ')
  js = once(js, before, after)
  new vm.Script(js)
  const setup = 'aboard setup https://aboard.mpakfm.ru/join#example --handle test.'
  const render = value => vm.runInNewContext(prompt, {e:{prompt:value}})
  assert.equal(render(oldIntro + setup), replacement + setup)
  assert.equal(render(replacement + setup), replacement + setup)
  assert.equal(render(undefined), undefined)
  output[name] = js
}
for (const [name, js] of Object.entries(output)) fs.writeFileSync(name, js)
