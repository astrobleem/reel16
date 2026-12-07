#ifndef REELHTTP_H
#define REELHTTP_H
#define REEL_HTTP_MAX 200000000UL
int reel_http_open(const char *url, unsigned long start, unsigned long *total);
int reel_http_read(int fd, void *out, unsigned count, int (*service)(void));
#endif
