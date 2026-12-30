"use strict";
const {test}=require("node:test");
const assert=require("node:assert/strict");
const vm=require("node:vm");
const {readFileSync}=require("node:fs");
function harness(fetch){
 const elements=new Map();
 const values={"sample-size":"10","before-key":"checkout-ui","after-key":"checkout-ui","before-version":"v1","after-version":"v1","before-percent":"12.50","after-percent":"100"};
 function element(){return {value:"",textContent:"",hidden:true,listeners:{},children:[],
  addEventListener(name,fn){this.listeners[name]=fn;},append(node){this.children.push(node);},
  replaceChildren(){this.children=[];},click(){this.clicked=true;}}}
 function get(id){
  if(!elements.has(id)){const e=element();if(id in values)e.value=values[id];elements.set(id,e);}
  return elements.get(id);
 }
 let downloads=0;
 const document={getElementById:get,createElement:tag=>tag==="a"?{click(){downloads++}}:element()};
 vm.runInNewContext(readFileSync(__dirname+"/app.js","utf8"),{document,fetch,TextEncoder,Blob,
  URL:{createObjectURL:()=>"blob:test",revokeObjectURL(){}},setTimeout:fn=>fn()});
 return {get,submit:()=>get("compare-form").listeners.submit({preventDefault(){}}),downloads:()=>downloads};
}
function report(payload){
 const subjects=JSON.parse(payload).subjects;
 const n=subjects.length;
 const sampled=new Set(subjects.map(s=>s.region+"/"+s.tier)).size;
 const coverage={targetedSegments:12,observedSegments:sampled,unobservedSegments:12-sampled};
 const decision={bucket:50,eligible:true,enabled:true,reason:"in_rollout"};
 return {algorithm:"rolloutlab-sha256-v1",sampleSize:n,sameBucketing:true,
  summary:{beforeEligible:n,afterEligible:n,beforeEnabled:n,afterEnabled:n,newlyEnabled:0,removed:0,stayedEnabled:n,stayedDisabled:0},
  targetingCoverage:{before:coverage,after:{...coverage}},
  segments:["north","south","east","west"].flatMap(region=>["free","pro","enterprise"].map(tier=>{
   const k=subjects.filter(s=>s.region===region&&s.tier===tier).length;
   return {region,tier,sampleSize:k,beforeTargeted:true,afterTargeted:true,summary:{beforeEligible:k,afterEligible:k,beforeEnabled:k,afterEnabled:k,newlyEnabled:0,removed:0,stayedEnabled:k,stayedDisabled:0}};
  })),
  rows:subjects.map(subject=>({subject,before:decision,after:decision,change:"stayed_enabled"}))};
}
test("local generator and exact decimal percentage, filter and export",async()=>{
 let calls=0,payload;
 const h=harness(async(url,r)=>{calls++;payload=r.body;return {ok:true,text:async()=>JSON.stringify(report(payload))};});
 assert.equal(calls,0);
 assert.equal(JSON.parse(h.get("subjects").value).length,10);
 await h.submit();
 assert.equal(calls,1);
 assert.equal(JSON.parse(payload).before.basisPoints,1250);
 assert.equal(JSON.parse(payload).after.basisPoints,10000);
 assert.equal(h.get("results").hidden,false,h.get("status").textContent);
 assert.equal(h.get("rows").children.length,10);
 const segments=h.get("segment-rows").children;
 assert.equal(segments.length,12);
 assert.equal(segments[0].children[0].textContent,"north / free");
 assert.equal(segments[0].children[1].textContent,"1");
 assert.equal(segments[0].children[3].textContent,"1 / 1");
 assert.equal(segments[11].children[1].textContent,"0");
 assert.equal(segments[11].children[3].textContent,"—");
 assert.equal(segments[11].children[6].textContent,"Targeted / Targeted · No sample");
 assert.equal(h.get("coverage-before").textContent,"Before: 10 of 12 targeted segments sampled; 2 unobserved.");
 h.get("change-filter").value="newly_enabled";
 h.get("change-filter").listeners.change();
 assert.equal(h.get("rows").children.length,0);
 h.get("download").listeners.click();
 assert.equal(h.downloads(),1);
 h.get("compare-form").listeners.input();
 h.get("download").listeners.click();
 assert.equal(h.downloads(),1);
 assert.equal(h.get("results").hidden,true);
});
test("preserves duplicate subject fields and suppresses stale response",async()=>{
 let respond,payload;
 const h=harness(async(url,r)=>{payload=r.body;return new Promise(resolve=>respond=resolve);});
 h.get("subjects").value='[{"id":"demo-1","id":"demo-2","region":"north","tier":"pro"}]';
 const pending=h.submit();
 assert.match(payload,/"id":"demo-1","id":"demo-2"/);
 h.get("compare-form").listeners.input();
 respond({ok:true,text:async()=>JSON.stringify(report(payload))});
 await pending;
 assert.equal(h.get("results").hidden,true);
 assert.match(h.get("status").textContent,/Inputs changed/);
});

test("rejects segment reports that do not reconcile",async()=> {
 const h=harness(async(url,r)=>{
  const broken=report(r.body);
  broken.segments[0].summary.removed=1;
  return {ok:true,text:async()=>JSON.stringify(broken)};
 });
 await h.submit();
 assert.equal(h.get("results").hidden,true);
 assert.match(h.get("status").textContent,/Unexpected segment counts/);
 h.get("download").listeners.click();
 assert.equal(h.downloads(),0);
});

test("rejects inconsistent coverage and renders targeted vs excluded empty segments",async()=>{
 const h=harness(async(url,r)=>{
  const actual=report(r.body);
  // Only north/free is sampled. A north rule targets all three north tiers.
  for(const segment of actual.segments)segment.afterTargeted=segment.region==="north";
  actual.targetingCoverage.after={targetedSegments:3,observedSegments:1,unobservedSegments:2};
  return {ok:true,text:async()=>JSON.stringify(actual)};
 });
 h.get("subjects").value='[{"id":"demo-1","region":"north","tier":"free"}]';
 h.get("after-region").value="north";
 await h.submit();
 assert.equal(h.get("results").hidden,false,h.get("status").textContent);
 assert.equal(h.get("segment-rows").children[11].children[6].textContent,"Targeted / Excluded · No sample");
 assert.equal(h.get("coverage-after").textContent,"After: 1 of 3 targeted segments sampled; 2 unobserved.");
 const broken=harness(async(url,r)=>{
  const actual=report(r.body);
  actual.targetingCoverage.after.unobservedSegments=0;
  return {ok:true,text:async()=>JSON.stringify(actual)};
 });
 await broken.submit();
 assert.equal(broken.get("results").hidden,true);
 assert.match(broken.get("status").textContent,/Targeting coverage does not match segments/);
});
