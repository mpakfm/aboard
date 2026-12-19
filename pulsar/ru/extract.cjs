const fs=require("fs"),s=fs.readFileSync("source.js","utf8"),ast=require('acorn').parse(s,{ecmaVersion:'latest',sourceType:'module'}),out=new Map()
function walk(v,par,anc){
 if(!v||typeof v!=='object')return;
 if(v.type==='Literal'&&typeof v.value==='string'&&/[a-zA-Z]/.test(v.value)){
 const k=anc.findLast(e=>e.type==='Property')?.key,key=k?.name||k?.value
 const a=out.get(v.value)||[];a.push([v.start,v.end,key,par.type,s.slice(v.start-35,v.start)]);out.set(v.value,a)
 }
 for(let a of Object.values(v)) if(a&&typeof a==='object')walk(a,v,anc.concat([v]))
}
walk(ast,null,[])
fs.writeFileSync('literals.json',JSON.stringify(Object.fromEntries(out)))
