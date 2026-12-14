def name: type=="string" and test("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}\\z");
def number_in($lo;$hi): type=="number" and floor==. and . >= $lo and . <= $hi;
def devices: type=="array" and length>0 and all(.[];name and .!="lo") and length==(unique|length);
def wan: keys==["network","table"] and (.network|name) and (.table|number_in(1;252) and .!=196 and .!=200);
if keys==["bypass","dns","ipv6","lan","mesh","meshFailClosedApproved","mode","port","version","wan1","wan2"] and .version==1 and .meshFailClosedApproved==true
   and (.lan|devices) and (.mesh|devices) and ((.lan+.mesh)|length==(unique|length))
   and (.bypass|type=="array" and all(.[];test("^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}\\z")))
   and (.mode=="exact" or .mode=="masked") and (.ipv6|type=="boolean")
   and (.port|number_in(1024;65535)) and .port!=.dns and (.dns==0 or (.dns|number_in(1024;65535)))
   and (.wan1|wan) and (.wan2|wan) and .wan1.table!=.wan2.table and .wan1.network!=.wan2.network
then . else error("invalid NetworkPlan v1") end
