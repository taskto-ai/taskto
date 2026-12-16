#include <stdio.h>
#include <errno.h>
#include <string.h>
#include <fcntl.h>
#include <unistd.h>

int main(int argc, char **argv) {
	int fd = open(argv[1], O_RDONLY);
	if (fd < 0) { printf("RESULT fdexec open: %s\n", strerror(errno)); return 1; }
	char path[64];
	snprintf(path, sizeof path, "/dev/fd/%d", fd);
	char *args[] = {path, NULL};
	char *env[] = {NULL};
	errno = 0;
	execve(path, args, env);
	printf("RESULT fdexec execve(%s): FAILED errno=%d (%s)\n", path, errno, strerror(errno));
	return 0;
}
