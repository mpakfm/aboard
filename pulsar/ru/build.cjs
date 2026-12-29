const fs=require('fs'),lit=require('./literals.json'),strings=require('./strings.json'),tr={...require('./ru1.json'),...require('./ru2.json')}
const s=fs.readFileSync('source.js','utf8'),sw=fs.readFileSync('switch.js','utf8')
const github = 'https://github.com/mpakfm/aboard';
const docs = github + '/blob/main/pulsar/README.md';
const upstreamHelp = 'href:"https://docs.comeaboard.dev",target:"_blank",rel:"noreferrer"';
const forkHelp = `href:${JSON.stringify(docs)},target:"_blank",rel:"noopener noreferrer"`;
let changes=[],miss=[]
for(let [id,ru] of Object.entries(tr)){
 const k=strings[id];if(!k||k===ru)continue
 let applied=false
 for(let [a,b,key,parent,ctx] of lit[k] || []){
 // Translate removedByWords values only, never status identifiers or comparisons.
 if(parent==='Property'&&((key==='self'&&k==='left')||(['person','board_owner','admin'].includes(key)&&k.startsWith('removed by ')))){
   changes.push([a,b,JSON.stringify(ru)]);applied=true;continue
 }
 if(['BinaryExpression','SwitchCase','MemberExpression','AssignmentExpression','NewExpression','ImportDeclaration'].includes(parent))continue
 if(parent==='Property'&&!['title','label','children','placeholder','description','aria-label','alt','hint','tooltip','what','owner-only','my-agents','subtitle','back','tasks','conversation','files','active','archived','deleted','empty','body','text','heading','detail','help','verb'].includes(key)) continue
 if(!/^[A-Z]/.test(k)&&!k.includes(' ')&&!['children','placeholder','label','title','aria-label','alt','hint','tooltip','description'].includes(key))continue
 if(['left','aria-label','role_changed'].includes(k))continue; if(k==='waiting on you'&&key!=='children')continue
 if(/^(Enter|Ctrl|Esc|Markdown|Tab|Home|End|Menu|Arrow|Escape|PageUp|PageDown|Image|Table|Text|Copy|Close)$/.test(k)&&parent==='CallExpression')continue
 if(parent==='CallExpression'&&!k.includes(' ')&&/\.\w+\($/.test(ctx))continue
 if(s[b]===':'&&s[a-1]==='{')continue
 changes.push([a,b,JSON.stringify(ru)]);applied=true
 }
 if(!applied)miss.push(k)
}
let out=s
for(let [a,b,t] of changes.sort((a,b)=>b[0]-a[0]))out=out.slice(0,a)+t+out.slice(b)
console.log(changes.length,miss.join('|').slice(0,800))
for(let [lang,code] of [['ru',out],['en',s]]){
if (code.split(upstreamHelp).length !== 2) throw new Error(`${lang}: expected one keyboard help link`);
code = code.replace(upstreamHelp, forkHelp);
let final='/* Aboard 0.1.7 · local modification: RU translation and RU/EN selector · Apache-2.0, see /aboard-license.txt */ '+code+'\n'+sw.trimEnd()+`(${JSON.stringify({ github, docs })});\n`
require('acorn').parse(final,{ecmaVersion:'latest'})
fs.writeFileSync(lang+'.js',final)
}
