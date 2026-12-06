"use strict";
const id=x=>document.getElementById(x);
let api, current=null, limit=200, busy=false;
const fmt=new Intl.NumberFormat("ru-RU");
function toggles(){ for(const k of ["open","verify","extract","more"]) id(k).disabled=busy||((k==="verify"||k==="extract")&&!current); }
function msg(text,cls=""){ id("status").textContent=text;id("status").className="status "+cls; }
function show(v){
 current=v; limit=200;id("archive-name").textContent=v.Name;id("archive-path").textContent=v.Path;render();
}
function render(){
 const entries=current?.Entries||[];id("count").textContent="· "+fmt.format(entries.length);
 id("table-wrap").hidden=entries.length===0;id("empty").hidden=entries.length!==0;id("empty").textContent="Архив пуст.";
 const frag=document.createDocumentFragment();
 for(const e of entries.slice(0,limit)){
  const r=document.createElement("tr");
  for(const [i,t] of [e.Name,e.Directory?"Папка":"Файл",e.Directory?"—":fmt.format(e.Bytes)+" Б"].entries()){
   const c=document.createElement("td");c.textContent=t;if(i===2)c.className="num";r.append(c);
  }
  frag.append(r);
 }
 id("entries").replaceChildren(frag);id("more").hidden=entries.length<=limit;
}
async function job(wait,fn){
 if(busy||!api)return;const previous=id("status").textContent, style=id("status").className;busy=true;toggles();msg(wait,"busy");
 try{const next=await fn();if(next)msg(next);else{id("status").textContent=previous;id("status").className=style;}}catch(e){msg("Не удалось выполнить действие. "+String(e),"error");}
 finally{busy=false;toggles();}
}
window.addEventListener("DOMContentLoaded",()=>{
 api=window.go?.main?.App;
 if(!api){msg("Не удалось подключиться к ядру Smart Archive.","error");id("open").disabled=true;return;}
 id("open").onclick=()=>job("Выберите ZIP…",async()=>{const v=await api.ChooseArchive();if(!v)return "";show(v);return "Содержимое загружено. Можно проверить ZIP или распаковать его.";});
 id("verify").onclick=()=>job("Проверка целостности…",async()=>{await api.Verify();return "Проверка пройдена: повреждений не обнаружено.";});
 id("extract").onclick=()=>job("Распаковка…",async()=>{const p=await api.Extract();return "Готово. Новая папка:\n"+p;});
 id("more").onclick=()=>{limit+=200;render();};
 job("Открываю ZIP…",async()=>{const v=await api.InitialArchive();if(!v)return "";show(v);return "Содержимое загружено.";});
});
