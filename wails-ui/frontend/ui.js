"use strict";
const id=x=>document.getElementById(x);
let api,current=null,source="",limit=200,busy=false;
const fmt=new Intl.NumberFormat("ru-RU");
const controlIDs=["tab-open","tab-create","open","verify","extract","more","read-password","pick-file","pick-folder","protect","new-password","confirm-password","create"];
function toggles(){
 for(const key of controlIDs) id(key).disabled=busy||(!current&&["verify","extract"].includes(key))||(key==="create"&&!source);
}
function msg(text,cls=""){id("status").textContent=text;id("status").className="status "+cls;}
function mode(create){
 id("open-view").hidden=create;id("create-view").hidden=!create;
 id("tab-open").classList.toggle("secondary",create);id("tab-create").classList.toggle("secondary",!create);
 id("tab-open").setAttribute("aria-pressed",String(!create));id("tab-create").setAttribute("aria-pressed",String(create));
 if(create) id("read-password").value=""; else clearWrite();
 msg(create?"Выберите файл или папку.":"Выберите ZIP для просмотра или распаковки.");
}
function clearWrite(){id("new-password").value="";id("confirm-password").value="";}
function show(v){
 current=v;limit=200;id("archive-name").textContent=v.Name;id("archive-path").textContent=v.Path;
 id("read-fields").hidden=!v.Encrypted;id("read-password").value="";render();
}
function render(){
 const entries=current?.Entries||[];
 id("count").textContent="· "+fmt.format(entries.length);
 id("table-wrap").hidden=entries.length===0;id("empty").hidden=entries.length!==0;id("empty").textContent="Архив пуст.";
 const frag=document.createDocumentFragment();
 for(const e of entries.slice(0,limit)){
  const r=document.createElement("tr");
  for(const [i,t] of [e.Name,e.Directory?"Папка":e.Encrypted?"Файл · AES-256":"Файл",e.Directory?"—":fmt.format(e.Bytes)+" Б"].entries()){
   const c=document.createElement("td");c.textContent=t;if(i===2)c.className="num";r.append(c);
  }
  frag.append(r);
 }
 id("entries").replaceChildren(frag);id("more").hidden=entries.length<=limit;
}
async function job(wait,fn){
 if(busy||!api)return;
 const previous=id("status").textContent,style=id("status").className;
 busy=true;toggles();msg(wait,"busy");
 try{const next=await fn();if(next)msg(next);else{id("status").textContent=previous;id("status").className=style;}}catch(e){msg("Не удалось выполнить действие. "+String(e),"error");}
 finally{busy=false;toggles();}
}
function archiveAction(extract){
 const pass=id("read-password").value;
 id("read-password").value="";
 return job(extract?"Распаковка…":"Проверка целостности…",async()=>{
  if(extract){const p=await api.Extract(pass);return "Готово. Новая папка:\n"+p;}
  await api.Verify(pass);return "Проверка пройдена: повреждений не обнаружено.";
 });
}
window.addEventListener("DOMContentLoaded",()=>{
 api=window.go?.main?.App;
 if(!api){msg("Не удалось подключиться к ядру Smart Archive.","error");for(const k of controlIDs)id(k).disabled=true;return;}
 id("tab-open").onclick=()=>mode(false);id("tab-create").onclick=()=>mode(true);
 id("open").onclick=()=>job("Выберите ZIP…",async()=>{const v=await api.ChooseArchive();if(!v)return "";show(v);return v.Encrypted?"Архив защищён. Для проверки или распаковки введите пароль.":"Содержимое загружено."});
 id("verify").onclick=()=>archiveAction(false);id("extract").onclick=()=>archiveAction(true);
 id("more").onclick=()=>{limit+=200;render();};
 const pick=folder=>job("Выберите источник…",async()=>{const p=await api.ChooseSource(folder);if(!p)return "";source=p;id("source-path").textContent=p;return "Источник выбран. Укажите параметры и сохраните ZIP.";});
 id("pick-file").onclick=()=>pick(false);id("pick-folder").onclick=()=>pick(true);
 id("protect").onchange=()=>{id("write-fields").hidden=!id("protect").checked;if(id("protect").checked)id("new-password").focus();else clearWrite();};
 id("create").onclick=()=>job("Выберите, куда сохранить ZIP…",async()=>{
  const protect=id("protect").checked,p=id("new-password").value,c=id("confirm-password").value;
  if(protect&&p!==c)throw new Error("Пароли не совпадают.");
  if(protect&&Array.from(p.trim()).length<12)throw new Error("Пароль должен содержать не менее 12 символов.");
  clearWrite();
  const out=await api.CreateArchive(protect,p,c);
  return out?"ZIP создан:\n"+out:"";
 });
 job("Открываю ZIP…",async()=>{const v=await api.InitialArchive();if(!v)return "";show(v);return v.Encrypted?"Архив защищён. Для проверки или распаковки введите пароль.":"Содержимое загружено.";});
});
