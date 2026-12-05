function userDataNal(payload){
 const raw=[5];let length=payload.length;while(length>=255){raw.push(255);length-=255;}raw.push(length,...payload,128);
 const encoded=[6];let zeros=0;for(const b of raw){if(zeros>=2&&b<=3){encoded.push(3);zeros=0;}encoded.push(b);zeros=b===0?zeros+1:0;}return new Uint8Array(encoded);
}
function protobuf(data,nal){
 const view=new DataView(data.buffer,data.byteOffset,data.byteLength);let p=0,found=false;const fields={};
 function varint(){let n=0,scale=1;for(let i=0;i<10&&p<data.length;i++){const b=data[p++];n+=(b&127)*scale;if(b<128)return n;scale*=128;}throw Error('Malformed protobuf');}
 try{while(p<data.length){
  const tag=varint(),field=Math.floor(tag/8),wire=tag&7;if(!field)throw Error('Invalid field');let value;
  if(wire===0)value=varint();
  else if(wire===5){if(p+4>data.length)throw Error('Truncated float');value=view.getFloat32(p,true);p+=4;}
  else if(wire===1){if(p+8>data.length)throw Error('Truncated double');value=view.getFloat64(p,true);p+=8;}
  else if(wire===2){const n=varint();if(!Number.isSafeInteger(n)||n<0||p+n>data.length)throw Error('Truncated field');p+=n;continue;}
  else throw Error('Unsupported field');
  if(([1,2,3,7,8,9,10].includes(field)&&wire===0)||([4,5,6].includes(field)&&wire===5)||([11,12].includes(field)&&wire===1)){fields[field]=value;found=true;}
 }}catch{return null;}
 // Omitted zero-valued scalars in a valid Tesla message remain genuine zero.
 return found?{valid:true,seiNal:nal,gear:fields[2]??0,autopilot:fields[10]??0,speed_mps:fields[4]??0,accelerator:fields[5]??0,steering_angle:fields[6]??0,left:Boolean(fields[7]),right:Boolean(fields[8]),brake:Boolean(fields[9]),latitude_deg:fields[11],longitude_deg:fields[12]}:null;
}
export function teslaMetadata(bytes,lengthSize=4){
 if(!(bytes instanceof Uint8Array)||!Number.isInteger(lengthSize)||lengthSize<1||lengthSize>4)return null;
 let pos=0;
 while(pos+lengthSize<=bytes.length){
  let size=0;for(let i=0;i<lengthSize;i++)size=size*256+bytes[pos++];if(size<=0||pos+size>bytes.length)return null;
  const nal=bytes.subarray(pos,pos+size);pos+=size;if((nal[0]&31)!==6||nal.length>65536)continue;
  const raw=[];let zeros=0;for(const b of nal.subarray(1)){if(zeros>=2&&b===3){zeros=0;continue;}raw.push(b);zeros=b===0?zeros+1:0;}
  let p=0;
  while(p<raw.length){
   if(p===raw.length-1&&raw[p]===128)break;
   let type=0,length=0;while(p<raw.length&&raw[p]===255){type+=255;p++;}if(p>=raw.length)break;type+=raw[p++];
   while(p<raw.length&&raw[p]===255){length+=255;p++;}if(p>=raw.length)break;length+=raw[p++];if(p+length>raw.length)break;
   const payload=new Uint8Array(raw.slice(p,p+length));p+=length;if(type!==5||payload.length<16||payload.length>16384)continue;
   let marker=-1;for(let i=0;i<payload.length-3;i++)if(payload[i]===66&&payload[i+1]===66&&payload[i+2]===66&&payload[i+3]===105){marker=i+4;break;}
   if(marker<0)continue;const result=protobuf(payload.subarray(marker),userDataNal(payload));if(result)return result;
  }
 }
 return null;
}
export const noOperation=()=>({valid:false,seiNal:null,gear:null,autopilot:null,speed_mps:null,accelerator:null,steering_angle:null,left:null,right:null,brake:null});
