"use strict";
const byId=id=>document.getElementById(id);
const form=byId("compare-form"), status=byId("status"), results=byId("results");
const button=byId("compare"), subjectInput=byId("subjects"), filter=byId("change-filter");
let revision=0, savedReport=null, savedText="";
const changes={newly_enabled:"Newly enabled",removed:"Removed",stayed_enabled:"Stayed enabled",stayed_disabled:"Stayed disabled"};
function setStatus(message,error=false){status.textContent=message;status.className=error?"error":"";}
function invalidate(){
 revision++;savedReport=null;savedText="";results.hidden=true;
}
function generate(){
 const n=Number(byId("sample-size").value);
 if(!Number.isInteger(n)||n<1||n>1000){setStatus("Choose an integer sample size from 1 through 1000.",true);return;}
 const regions=["north","south","east","west"],tiers=["free","pro","enterprise"];
 subjectInput.value=JSON.stringify(Array.from({length:n},(_,i)=>({
   id:"demo-"+String(i+1).padStart(4,"0"),region:regions[i%regions.length],tier:tiers[i%tiers.length]
 })),null,2);
 invalidate();setStatus("Generated "+n+" synthetic subjects. Compare to see their decisions.");
}
function basisPoints(value){
 // The number input uses decimal strings. Construct exact integer basis points.
 const match=/^([0-9]{1,3})(?:\.([0-9]{1,2}))?$/.exec(value);
 if(!match)throw Error("Use a percentage with up to two decimal places, e.g. 12.50.");
 const n=Number(match[1])*100+Number((match[2]||"").padEnd(2,"0"));
 if(n>10000)throw Error("Percentage must be 0 through 100.");
 return n;
}
function configuration(side){
 const rules=[];
 for(const attribute of ["region","tier"]){
  const equals=byId(side+"-"+attribute).value;
  if(equals)rules.push({attribute,equals});
 }
 return {flagKey:byId(side+"-key").value,cohortVersion:byId(side+"-version").value,
  basisPoints:basisPoints(byId(side+"-percent").value),rules};
}
function add(parent,tag,value,css){
 const node=document.createElement(tag);node.textContent=value;
 if(css)node.className=css;
 parent.append(node);return node;
}
function drawRows(){
 const target=byId("rows");target.replaceChildren();
 const matching=savedReport.rows.filter(row=>!filter.value||row.change===filter.value);
 for(const row of matching){
  const tr=add(target,"tr","");
  add(tr,"td",row.subject.id+" · "+row.subject.region+" / "+row.subject.tier);
  for(const d of [row.before,row.after]){
   const reason=d.reason==="rule_mismatch"?"rule mismatch: "+d.failedRule:
     d.enabled?"inside rollout":"outside rollout";
   add(tr,"td",(d.enabled?"Enabled":"Disabled")+" · bucket "+d.bucket+" · "+reason);
  }
  add(tr,"td",changes[row.change]);
 }
 byId("visible-count").textContent="Showing "+matching.length+" of "+savedReport.sampleSize+" synthetic subjects.";
}
function drawSegments(segments){
 const target=byId("segment-rows");target.replaceChildren();
 for(const segment of segments){
  const tr=add(target,"tr","");
  const label=add(tr,"th",segment.region+" / "+segment.tier);
  label.scope="row";
  add(tr,"td",String(segment.sampleSize));
  const s=segment.summary;
  add(tr,"td",segment.sampleSize?s.beforeEligible+" / "+s.afterEligible:"—");
  add(tr,"td",segment.sampleSize?s.beforeEnabled+" / "+s.afterEnabled:"—");
  add(tr,"td",segment.sampleSize?String(s.newlyEnabled):"—");
  add(tr,"td",segment.sampleSize?String(s.removed):"—");
  const before=segment.beforeTargeted?"Targeted":"Excluded";
  const after=segment.afterTargeted?"Targeted":"Excluded";
  add(tr,"td",before+" / "+after+(segment.sampleSize===0?" · No sample":""));
 }
}
function coverageText(label,coverage){
 return label+": "+coverage.observedSegments+" of "+coverage.targetedSegments+
  " targeted segments sampled; "+coverage.unobservedSegments+" unobserved.";
}
function drawDistribution(report){
 const distribution=report.bucketDistribution,target=byId("distribution-rows");
 target.replaceChildren();
 byId("bucket-changes").textContent=distribution.changedBucket+" of "+report.sampleSize+
  " synthetic subjects changed exact bucket (including moves within one range).";
 for(const range of distribution.ranges){
  const tr=add(target,"tr","");
  add(tr,"th",range.startInclusive+"–"+(range.endExclusive-1)).scope="row";
  for(const key of ["sampled","eligible","enabled"])
   add(tr,"td",range.before[key]+" / "+range.after[key]);
 }
}
function validateDistribution(report){
 const d=report.bucketDistribution;
 if(!d||!Array.isArray(d.ranges)||d.ranges.length!==10)
  throw Error("Unexpected bucket distribution.");
 const makeCounts=()=>({sampled:0,eligible:0,enabled:0});
 const expected=Array.from({length:10},()=>({before:makeCounts(),after:makeCounts()}));
 let changed=0;
 for(const row of report.rows){
  if(row.before.bucket!==row.after.bucket)changed++;
  for(const side of ["before","after"]){
   const decision=row[side],counts=expected[Math.floor(decision.bucket/1000)][side];
   counts.sampled++;
   if(decision.eligible)counts.eligible++;
   if(decision.enabled)counts.enabled++;
  }
 }
 if(d.changedBucket!==changed||(report.sameBucketing&&changed!==0))
  throw Error("Bucket changes do not match subject decisions.");
 for(const [i,range] of d.ranges.entries()){
  if(range?.startInclusive!==i*1000||range.endExclusive!==(i+1)*1000)
   throw Error("Unexpected bucket range.");
  for(const side of ["before","after"]){
   if(!range[side]||Object.keys(expected[i][side]).some(key=>range[side][key]!==expected[i][side][key]))
    throw Error("Bucket distribution does not match subject decisions.");
  }
 }
 for(const side of ["before","after"]){
  for(const key of ["eligible","enabled"]){
   const total=expected.reduce((sum,range)=>sum+range[side][key],0);
   if(total!==report.summary[side+(key==="eligible"?"Eligible":"Enabled")])
    throw Error("Bucket totals do not match summary.");
  }
 }
}
function drawReport(report){
 byId("scope").textContent=report.sampleSize+" synthetic subjects · "+report.algorithm;
 byId("bucketing").textContent=report.sameBucketing?
  "Stable bucketing: both configurations use the same key and cohort version.":
  "Different key or cohort version: subjects may be re-bucketed.";
 const s=report.summary,target=byId("counts");
 target.replaceChildren();
 const metrics=[
  ["Eligible before",s.beforeEligible],["Eligible after",s.afterEligible],
  ["Enabled before",s.beforeEnabled],["Enabled after",s.afterEnabled],
  ["Newly enabled",s.newlyEnabled],["Removed",s.removed],
  ["Stayed enabled",s.stayedEnabled],["Stayed disabled",s.stayedDisabled]
 ];
 for(const [label,count] of metrics){
  const item=add(target,"div","","metric");
  add(item,"span",label);add(item,"strong",String(count));
 }
 byId("coverage-before").textContent=coverageText("Before",report.targetingCoverage.before);
 byId("coverage-after").textContent=coverageText("After",report.targetingCoverage.after);
 drawDistribution(report);drawSegments(report.segments);filter.value="";drawRows();results.hidden=false;
}
function validateReport(report,n){
 if(report?.algorithm!=="rolloutlab-sha256-v1"||report.sampleSize!==n||!Array.isArray(report.rows)||report.rows.length!==n||
  typeof report.sameBucketing!=="boolean"||!report.summary)throw Error("Unexpected comparison response.");
 const fields=["beforeEligible","afterEligible","beforeEnabled","afterEnabled","newlyEnabled","removed","stayedEnabled","stayedDisabled"];
 if(fields.some(key=>!Number.isInteger(report.summary[key])||report.summary[key]<0||report.summary[key]>n))throw Error("Unexpected comparison counts.");
 const regions=["north","south","east","west"],tiers=["free","pro","enterprise"];
 if(!Array.isArray(report.segments)||report.segments.length!==12)throw Error("Unexpected segment breakdown.");
 const totals=Object.fromEntries(fields.map(key=>[key,0]));
 const coverage={before:{targetedSegments:0,observedSegments:0,unobservedSegments:0},
  after:{targetedSegments:0,observedSegments:0,unobservedSegments:0}};
 let size=0;
 for(const [i,segment] of report.segments.entries()){
  const count=segment?.sampleSize,s=segment?.summary;
  if(segment?.region!==regions[Math.floor(i/3)]||segment?.tier!==tiers[i%3]||
   !Number.isInteger(count)||count<0||count>n||!s||
   fields.some(key=>!Number.isInteger(s[key])||s[key]<0||s[key]>count)||
   s.beforeEnabled!==s.stayedEnabled+s.removed||s.afterEnabled!==s.stayedEnabled+s.newlyEnabled||
   s.beforeEnabled>s.beforeEligible||s.afterEnabled>s.afterEligible||
   s.stayedEnabled+s.stayedDisabled+s.newlyEnabled+s.removed!==count)
   throw Error("Unexpected segment counts.");
  for(const [side,targeted] of [["before",segment.beforeTargeted],["after",segment.afterTargeted]]){
   if(typeof targeted!=="boolean"||s[side+"Eligible"]!==(targeted?count:0))throw Error("Unexpected targeting coverage.");
   if(targeted){
    coverage[side].targetedSegments++;
    coverage[side][count>0?"observedSegments":"unobservedSegments"]++;
   }
  }
  size+=count;
  for(const key of fields)totals[key]+=s[key];
 }
 if(size!==n||fields.some(key=>totals[key]!==report.summary[key]))throw Error("Segment totals do not match summary.");
 for(const side of ["before","after"]){
  const actual=report.targetingCoverage?.[side],expected=coverage[side];
  if(!actual||Object.keys(expected).some(key=>actual[key]!==expected[key]))
   throw Error("Targeting coverage does not match segments.");
 }
 for(const row of report.rows){
  if(typeof row?.subject?.id!=="string"||!Object.hasOwn(changes,row.change)||
   [row.before,row.after].some(d=>!d||!Number.isInteger(d.bucket)||d.bucket<0||d.bucket>9999||typeof d.eligible!=="boolean"||typeof d.enabled!=="boolean"||(d.enabled&&!d.eligible)||!["rule_mismatch","in_rollout","outside_rollout"].includes(d.reason)))
   throw Error("Unexpected subject decision.");
 }
 validateDistribution(report);
}
form.addEventListener("input",()=>{invalidate();setStatus("Inputs changed. Compare to refresh the result.");});
byId("generate").addEventListener("click",generate);
filter.addEventListener("change",()=>{if(savedReport)drawRows();});
form.addEventListener("submit",async event=>{
 event.preventDefault();
 if(button.disabled)return;
 invalidate();const started=revision;
 try{
  const subjects=JSON.parse(subjectInput.value);
  if(!Array.isArray(subjects)||subjects.length<1||subjects.length>1000)throw Error("Provide 1 through 1000 synthetic subjects.");
  // Preserve original subject JSON, including duplicate keys, for API validation.
  const payload='{"before":'+JSON.stringify(configuration("before"))+',"after":'+JSON.stringify(configuration("after"))+',"subjects":'+subjectInput.value+'}';
  if(new TextEncoder().encode(payload).length>128*1024)throw Error("Request must be at most 128 KiB.");
  button.disabled=true;setStatus("Simulating rollout…");
  const response=await fetch("/api/compare",{method:"POST",headers:{"Content-Type":"application/json"},body:payload});
  const text=await response.text();
  if(revision!==started)return;
  const report=JSON.parse(text);
  if(!response.ok)throw Error(typeof report?.error==="string"?report.error:"Comparison failed.");
  validateReport(report,subjects.length);
  savedReport=report;savedText=text;drawReport(report);setStatus("Comparison ready.");
 }catch(error){
  if(revision===started){savedReport=null;savedText="";results.hidden=true;setStatus(error.message||"Comparison failed.",true);}
 }finally{button.disabled=false;}
});
byId("download").addEventListener("click",()=>{
 if(!savedText)return;
 const url=URL.createObjectURL(new Blob([savedText],{type:"application/json"}));
 const link=document.createElement("a");link.href=url;link.download="rolloutlab-report.json";link.click();
 setTimeout(()=>URL.revokeObjectURL(url),500);
});
generate();
