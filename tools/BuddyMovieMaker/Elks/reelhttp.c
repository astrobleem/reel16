/* GPL-3.0-or-later. Direct reads from the elksTV movie endpoint. */
#include "reelhttp.h"
#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/select.h>
#include <sys/socket.h>
#include <sys/time.h>
#include <unistd.h>

static unsigned long ms(void)
{
    struct timeval t;
    gettimeofday(&t,0);
    return (unsigned long)t.tv_sec*1000UL+(unsigned long)t.tv_usec/1000UL;
}
static int wait_fd(int fd,int writing,unsigned long until,int (*service)(void))
{
    while ((long)(ms()-until)<0 && (!service || service())) {
        fd_set set;
        struct timeval step={0,40000};
        int n;
        FD_ZERO(&set);FD_SET(fd,&set);
        n=select(fd+1,writing?0:&set,writing?&set:0,0,&step);
        if(n>0)return 1;
        if(n<0&&errno!=EINTR)return 0;
    }
    return 0;
}
static int read_until(int fd,void *out,unsigned count,unsigned long until,int (*service)(void))
{
    while(wait_fd(fd,0,until,service)) {
        int n=read(fd,out,count);
        if(n>=0)return n;
        if(errno!=EINTR&&errno!=EAGAIN)break;
    }
    return -1;
}
int reel_http_read(int fd,void *out,unsigned count,int (*service)(void))
{
    return read_until(fd,out,count,ms()+4000UL,service);
}
static int digit(char c){return c>='0'&&c<='9';}
static int dec(const char **p,unsigned long *value)
{
    unsigned long n=0;
    if(!digit(**p))return 0;
    do {
        unsigned d=(unsigned)(*(*p)++-'0');
        if(n>(REEL_HTTP_MAX-d)/10UL)return 0;
        n=n*10UL+d;
    }while(digit(**p));
    *value=n;
    return 1;
}
static int get_line(int fd,char *out,unsigned size,unsigned *budget,unsigned long until)
{
    unsigned n=0;
    char c;
    while(*budget && n+1<size) {
        --*budget;
        if(read_until(fd,&c,1,until,0)!=1)return 0;
        if(c=='\r') {
            if(!*budget)return 0;
            --*budget;
            if(read_until(fd,&c,1,until,0)!=1 || c!='\n')return 0;
            out[n]=0;return 1;
        }
        if(c!='\t'&&(c<' '||c>'~'))return 0;
        out[n++]=c;
    }
    return 0;
}
static int target(const char *url,struct sockaddr_in *addr,char *host,const char **path)
{
    const char *p,*end;
    unsigned long ip=0,part,port=80;
    unsigned i,len;
    if(strncmp(url,"http://",7))return 0;
    p=url+7;
    for(i=0;i<4;i++){
        end=p;
        if(!dec(&p,&part)||p-end>3||part>255||(!i&&(!part||part>=224)))return 0;
        ip=ip<<8|part;
        if(i<3&&*p++!='.')return 0;
    }
    if(*p==':'){
        ++p;if(!dec(&p,&port)||!port||port>65535UL)return 0;
    }
    len=(unsigned)(p-(url+7));
    if(*p!='/'||len>21||!p[1]||strlen(p)>72)return 0;
    memcpy(host,url+7,len);host[len]=0;
    *path=p;
    for(;*p;p++){
        char c=*p;
        if(!(digit(c)||(c>='A'&&c<='Z')||(c>='a'&&c<='z')||c=='.'||c=='_'||c=='-'||c=='/'))return 0;
    }
    memset(addr,0,sizeof(*addr));
    addr->sin_family=AF_INET;addr->sin_port=htons((unsigned)port);addr->sin_addr.s_addr=htonl(ip);
    return 1;
}
int reel_http_open(const char *url,unsigned long start,unsigned long *total)
{
    struct sockaddr_in remote;
    unsigned long first=0,last=0,whole=0,len=0,until;
    int fd,n,seen_len=0,seen_range=0,ok=0;
    unsigned budget=2048;
    char host[22],line[256],range[48];
    const char *path,*v,*p;
    void (*old)(int);
#ifdef ELKS
    struct sockaddr_in local;
    struct linger linger={1,0};
#endif
    if(!target(url,&remote,host,&path))return -1;
    fd=socket(AF_INET,SOCK_STREAM,0);
    if(fd<0)return -1;
    if(fd>=FD_SETSIZE)goto out;
#ifdef ELKS
    memset(&local,0,sizeof(local));local.sin_family=AF_INET;
    if(bind(fd,(struct sockaddr *)&local,sizeof(local))<0)goto out;
    setsockopt(fd,SOL_SOCKET,SO_LINGER,&linger,sizeof(linger));
    if(in_connect(fd,(struct sockaddr *)&remote,sizeof(remote),4)<0)goto out;
#else
    if(connect(fd,(struct sockaddr *)&remote,sizeof(remote))<0)goto out;
#endif
    if(fcntl(fd,F_SETFL,O_NONBLOCK)<0)goto out;
    range[0]=0;
    if(start)snprintf(range,sizeof(range),"Range: bytes=%lu-\r\n",start);
    n=snprintf(line,sizeof(line),"GET %s HTTP/1.0\r\nHost: %s\r\nConnection: close\r\n%s\r\n",path,host,range);
    if(n<0||(unsigned)n>=sizeof(line))goto out;
    p=line;until=ms()+4000UL;
    old=signal(SIGPIPE,SIG_IGN);
    while(n && wait_fd(fd,1,until,0)){
        int sent=write(fd,p,n);
        if(sent<0&&(errno==EINTR||errno==EAGAIN))continue;
        if(sent<=0)break;
        p+=sent;n-=sent;
    }
    if(old!=SIG_ERR)signal(SIGPIPE,old);
    if(n||!get_line(fd,line,sizeof(line),&budget,until)||
       (strncmp(line,"HTTP/1.0 ",9)&&strncmp(line,"HTTP/1.1 ",9))||
       strncmp(line+9,start?"206 ":"200 ",4))goto out;
    for(;;){
        char *colon,*key;
        if(!get_line(fd,line,sizeof(line),&budget,until))goto out;
        if(!line[0])break;
        colon=strchr(line,':');
        if(!colon)goto out;
        *colon++=0;
        for(key=line;*key;key++)if(*key>='A'&&*key<='Z')*key+='a'-'A';
        v=colon;while(*v==' '||*v=='\t')++v;
        if(!strcmp(line,"content-length")){
            if(seen_len++||!dec(&v,&len)||*v||!len)goto out;
        }else if(!strcmp(line,"content-range")){
            if(seen_range++||strncmp(v,"bytes ",6))goto out;
            v+=6;
            if(!dec(&v,&first)||*v++!='-'||!dec(&v,&last)||*v++!='/'||!dec(&v,&whole)||*v)goto out;
        }else if(!strcmp(line,"transfer-encoding")||!strcmp(line,"content-encoding"))goto out;
    }
    if(seen_len && (!start?!seen_range:(seen_range&&first==start&&whole>start&&last==whole-1&&len==whole-start))){
        *total=start?whole:len;ok=1;
    }
out:
    if(!ok){close(fd);return -1;}
    return fd;
}
