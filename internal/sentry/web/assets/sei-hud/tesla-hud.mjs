export const layouts={
 six:{width:1920,height:916,slots:[['left_pillar',0,84,640,416],['front',640,84,640,416],['right_pillar',1280,84,640,416],['left_repeater',0,500,640,416],['back',640,500,640,416],['right_repeater',1280,500,640,416]]},
 four_grid:{width:1536,height:1080,slots:[['front',0,84,768,498],['back',768,84,768,498],['left_repeater',0,582,768,498],['right_repeater',768,582,768,498]]},
 front_hero:{width:1920,height:1020,slots:[['front',0,84,1440,936],['left_repeater',1440,84,480,312],['back',1440,396,480,312],['right_repeater',1440,708,480,312]]},
 front_hero_top:{width:1920,height:1742,slots:[['front',0,84,1920,1244],['left_repeater',0,1328,640,414],['back',640,1328,640,414],['right_repeater',1280,1328,640,414]]},
 rear_hero:{width:1920,height:1020,slots:[['back',0,84,1440,936],['left_repeater',1440,84,480,312],['front',1440,396,480,312],['right_repeater',1440,708,480,312]]}
};
for(const camera of ['front','back','left_pillar','right_pillar','left_repeater','right_repeater'])layouts[camera]={singleCamera:camera,slots:[[camera,0,84,1920,1244]]};
const labels={front:'前方',back:'后方',left_pillar:'左侧 B柱',right_pillar:'右侧 B柱',left_repeater:'左侧翼子板',right_repeater:'右侧翼子板'};
const WHITE='#f4f6f8',BLUE='#0066ff',RED='#ff4040',GREEN='#32ff6e';
export function fitFrame(sourceWidth,sourceHeight,x,y,width,height){
 const scale=Math.min(width/sourceWidth,height/sourceHeight);
 const w=sourceWidth*scale,h=sourceHeight*scale;
 return [x+(width-w)/2,y+(height-h)/2,w,h];
}
export function drawCameraLabel(ctx,label,x,y,size){
 ctx.save();ctx.font=`${size}px TeslaHUD, sans-serif`;ctx.textAlign='left';ctx.textBaseline='alphabetic';
 const padX=Math.max(3,size*.35),padY=Math.max(2,size*.2);
 ctx.fillStyle='rgba(0,0,0,.45)';ctx.beginPath();ctx.roundRect(x-padX,y-size-padY,ctx.measureText(label).width+padX*2,size+padY*2,Math.max(2,size*.25));ctx.fill();
 ctx.lineJoin='round';ctx.strokeStyle='#000000d9';ctx.lineWidth=Math.max(1.5,size*.1);
 ctx.strokeText(label,x,y);ctx.fillStyle=WHITE;ctx.fillText(label,x,y);ctx.restore();
}
const number=x=>x!==null&&x!==undefined&&Number.isFinite(Number(x))?Number(x):null;
export class HUD{
 async init({assetBase='./live-assets/',timeZone='Asia/Shanghai'}={}){
  const base=new URL(assetBase,import.meta.url);
  const asset=name=>new URL(name,base);
  this.icons={};
  await Promise.all([
   (async()=>{const font=new FontFace('TeslaHUD','url('+JSON.stringify(String(asset('hud.woff2')))+')');await font.load();(globalThis.fonts||globalThis.document?.fonts).add(font);})(),
   ...['steering','steering-blue','brake','brake-red','pedal','pedal-blue'].map(async name=>{const r=await fetch(asset(name+'.png'),{credentials:'same-origin'});if(!r.ok)throw Error('仪表资源加载失败');this.icons[name]=await createImageBitmap(await r.blob());})
  ]);
  this.ribbon=new OffscreenCanvas(480,21);
  this.ribbonContext=this.ribbon.getContext('2d',{alpha:false});
  this.softRibbon=new OffscreenCanvas(480,21);
  this.softContext=this.softRibbon.getContext('2d',{alpha:false});
  this.glassRibbon=new OffscreenCanvas(480,21);
  this.glassContext=this.glassRibbon.getContext('2d',{alpha:false});
  this.dateFormatter=new Intl.DateTimeFormat('sv-SE',{timeZone,hour12:false,year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit'});
  this.textWidths=new Map();this.fittedLines=new Map();
 }
 width(ctx,text,size){
  const key=size+'|'+text;if(this.textWidths.has(key))return this.textWidths.get(key);
  ctx.font=`${size}px TeslaHUD`;const width=ctx.measureText(text).width;
  if(this.textWidths.size>=128)this.textWidths.clear();this.textWidths.set(key,width);return width;
 }
 fit(ctx,text,width){
  if(width<=0||this.width(ctx,'…',16)>width)return '';
  const key=width+'|'+text;if(this.fittedLines.has(key))return this.fittedLines.get(key);
  let value=text;while(value.length&&this.width(ctx,value,16)>width)value=value.slice(0,-2)+'…';
  if(this.fittedLines.size>=64)this.fittedLines.clear();this.fittedLines.set(key,value);return value;
 }
 prepareBackground(layout,frames,drawVideo){
  if(layout.slots.length!==6||layout.previewCheap){this.preparedFrames=frames;return;}
  const hudHeight=layout.hudHeight||84;
  // Sample decoded source frames, never read the full, already presented canvas.
  // Both blur passes run on 480x21 pixels; HUD text/icons remain full resolution.
  const rctx=this.ribbonContext;rctx.fillStyle='#000';rctx.fillRect(0,0,480,21);
  rctx.save();rctx.translate(0,21);rctx.scale(1,-1);
  for(const [camera,x,y,width,height] of layout.slots){
   if(y>=hudHeight*2||y+height<=hudHeight)continue;
   const rect=[x/layout.width*480,(y-hudHeight)/hudHeight*21,width/layout.width*480,height/hudHeight*21];
   if(drawVideo)drawVideo(rctx,frames[camera],...rect);else frames[camera]?.draw(rctx,...rect);
  }
  rctx.restore();
  const soft=this.softContext;
  soft.fillStyle='#000';soft.fillRect(0,0,480,21);
  soft.filter=layout.previewCheap?'none':'blur(1.25px)';soft.drawImage(this.ribbon,0,0);soft.filter='none';
  const glass=this.glassContext;glass.fillStyle='#000';glass.fillRect(0,0,480,21);
  glass.filter=layout.previewCheap?'none':'blur(2px)';glass.drawImage(this.ribbon,0,0);glass.filter='none';
  this.preparedFrames=frames;
 }
 background(ctx,layout,frames,w,hudHeight){if(layout.clearBg)return;if(layout.slots.length===6&&layout.previewCheap){ctx.fillStyle='#26323d';ctx.fillRect(0,0,w,84);return;}if(layout.slots.length!==6)return this.originalBackground(ctx,layout,frames,w,hudHeight);ctx.drawImage(this.softRibbon,0,0,w,84);}
 glassBackground(ctx,layout,w){
  if(layout.slots.length===6&&layout.previewCheap)return;
  if(layout.slots.length!==6)return this.originalGlassBackground(ctx,layout,w);
  ctx.drawImage(this.glassRibbon,0,0,w,84);
 }
 originalBackground(ctx,layout,frames,w,hudHeight){
  // Sample decoded source frames, never read the full, already presented canvas.
  // Both blur passes run on 480x21 pixels; HUD text/icons remain full resolution.
  const rctx=this.ribbonContext;rctx.fillStyle='#000';rctx.fillRect(0,0,480,21);
  rctx.save();rctx.translate(0,21);rctx.scale(1,-1);
  for(const [camera,x,y,width,height] of layout.slots){
   if(y>=hudHeight*2||y+height<=hudHeight)continue;
   frames[camera]?.draw(rctx,x/layout.width*480,(y-hudHeight)/hudHeight*21,width/layout.width*480,height/hudHeight*21);
  }
  rctx.restore();
  const soft=this.softContext;
  soft.fillStyle='#000';soft.fillRect(0,0,480,21);
  soft.filter=layout.previewCheap?'none':'blur(1.25px)';soft.drawImage(this.ribbon,0,0);soft.filter='none';
  ctx.drawImage(this.softRibbon,0,0,w,84);
 }
 originalGlassBackground(ctx,layout,w){
  const soft=this.softContext;soft.fillStyle='#000';soft.fillRect(0,0,480,21);
  soft.filter=layout.previewCheap?'none':'blur(2px)';soft.drawImage(this.ribbon,0,0);soft.filter='none';
  ctx.drawImage(this.softRibbon,0,0,w,84);
 }
 text(ctx,value,x,y,size=13,color=WHITE,align='center'){
  ctx.font=`${size}px TeslaHUD,system-ui,sans-serif`;ctx.fillStyle=color;ctx.textAlign=align;ctx.textBaseline='alphabetic';ctx.fillText(String(value),x,y);
 }
 image(ctx,name,x,y,w,h,angle=0){const src=typeof name==='string'?this.icons[name]:name;ctx.save();ctx.translate(x,y);if(angle)ctx.rotate(angle*Math.PI/180);ctx.drawImage(src,-w/2,-h/2,w,h);ctx.restore();}
 wheelTint(){if(!this._wt){const c=document.createElement('canvas');c.width=64;c.height=64;const g=c.getContext('2d');g.drawImage(this.icons.steering,0,0,64,64);g.globalCompositeOperation='source-in';g.fillStyle='#35c7ff';g.fillRect(0,0,64,64);this._wt=c;}return this._wt;}
 draw(ctx,layout,frames,t,wallTime,event,frameTime){
  if(this.preparedFrames!==frames)this.prepareBackground(layout,frames);
  const hudHeight=layout.hudHeight||84,scale=layout.hudScale||1;ctx.save();ctx.scale(scale,hudHeight/84);
  const w=layout.width/scale,c=w/2,st=layout.fill?(w-24)/592:1,left=c-296*st,right=c+296*st;
  ctx.save();this.background(ctx,layout,frames,w,hudHeight);
  if(!layout.clearBg){ctx.fillStyle='#00000034';ctx.fillRect(0,0,w,84);}
  ctx.save();ctx.beginPath();ctx.roundRect(left,4,592*st,76,24);ctx.clip();this.glassBackground(ctx,layout,w);
  const gradient=ctx.createLinearGradient(0,4,0,80);gradient.addColorStop(0,'#0e151ba0');gradient.addColorStop(1,'#0e151b7d');ctx.fillStyle=gradient;ctx.fillRect(left,4,592*st,76);ctx.restore();
  ctx.strokeStyle='#ebf5ff16';ctx.lineWidth=.5;ctx.beginPath();ctx.roundRect(left+.3,4.3,592*st-.6,75.4,24);ctx.stroke();
  const gear={0:['P','驻车档'],1:['D','前进'],2:['R','倒车'],3:['N','空档']}[t.gear]||['-','未知'];
  this.text(ctx,gear[0],c-224*st,45,34,BLUE);this.text(ctx,'档位-'+gear[1],c-224*st,75);
  const angle=number(t.steering_angle);this.image(ctx,'steering-blue',c-128*st,32,34,34,angle||0);
  this.text(ctx,angle===null?'方向盘 --':`方向盘 ${angle>=0?'+':''}${angle.toFixed(1)}°`,c-128*st,75);
  const blinking=(frameTime*1.5)%1<.5;
  for(const [x,active,flip] of [[c-59*st,t.left,false],[c+59*st,t.right,true]]){
   ctx.save();ctx.translate(x,32);if(flip)ctx.scale(-1,1);ctx.fillStyle=active&&blinking?GREEN:'#b4b4b9';ctx.beginPath();ctx.moveTo(-13,0);ctx.lineTo(0,-12);ctx.lineTo(0,-5);ctx.lineTo(13,-5);ctx.lineTo(13,5);ctx.lineTo(0,5);ctx.lineTo(0,12);ctx.closePath();ctx.fill();ctx.restore();
  }
  const speed=number(t.speed_mps);this.text(ctx,speed===null?'--':Math.round(Math.abs(speed)*3.6),c,45,34);this.text(ctx,'km/h',c,58,11,'#bcc3cb');
  this.text(ctx,t.valid===false?'遥测缺失':({0:'手动',1:'FSD',2:'自动转向',3:'自适应巡航'})[t.autopilot]||'未知',c,75,13,[1,2,3].includes(t.autopilot)?BLUE:WHITE);
  this.image(ctx,t.brake?'brake-red':'brake',c+128*st,32,44,40);this.text(ctx,t.brake===null||t.brake===undefined?'刹车 --':'刹车',c+128*st,75,13,t.brake?RED:WHITE);
  const pedal=number(t.accelerator);this.image(ctx,'pedal',c+224*st,32,28,56);
  if(pedal>0){ctx.save();const cutoff=32-28+(30-24*Math.min(100,pedal)/100)*1.4;ctx.beginPath();ctx.rect(c+224*st-14,cutoff,28,60-cutoff);ctx.clip();this.image(ctx,'pedal-blue',c+224*st,32,28,56);ctx.restore();}
  this.text(ctx,pedal===null?'电门 --':`电门 ${Math.max(0,Math.min(100,pedal)).toFixed(0)}%`,c+224*st,75);
  const second=Math.floor(wallTime/1000);if(second!==this.dateSecond){this.dateSecond=second;this.dateText=this.dateFormatter.format(new Date(wallTime));}
  const date=this.dateText,dateWidth=this.width(ctx,date,16),timeX=left-40-dateWidth;
  const ink=layout.outerInk||WHITE;
  if(layout.width>=900&&!layout.fill){ctx.save();ctx.shadowColor='rgba(0,0,0,.5)';ctx.shadowBlur=3;ctx.shadowOffsetY=1;
  this.text(ctx,'录像时间',timeX,36,16,ink,'left');this.text(ctx,date,timeX,62,16,ink,'left');
  const lat=number(t.latitude_deg),lon=number(t.longitude_deg),live=lat!==null&&lon!==null&&Math.abs(lat)<=90&&Math.abs(lon)<=180&&(lat||lon),coord=live?[lat,lon]:event.coordinates;
  const lines=['事件地点  '+(event.location||'未提供'),coord?`${live?'SEI':'事件'}坐标  ${coord[0].toFixed(5)}, ${coord[1].toFixed(5)}`:'SEI 坐标  未提供'];
  for(let i=0;i<2;i++){const line=this.fit(ctx,lines[i],w-right-56);this.text(ctx,line,right+40,36+i*26,16,ink,'left');}
  ctx.restore();}
  ctx.restore();ctx.restore();
  for(const [camera,x,y,width] of layout.slots){
   const scale=layout.singleCamera?layout.width/1920:width/640,size=Math.max(12,20*scale),pad=11*scale,margin=Math.max(6,12*scale),label=labels[camera]+(frames[camera]?'':' · 无视频');
   drawCameraLabel(ctx,label,x+margin+pad,y+margin+7*scale+size*.85,size);
  }
 }
 close(){for(const icon of Object.values(this.icons||{}))icon.close();}
}
