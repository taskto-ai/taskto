#include <stdio.h>
#include <stdlib.h>
#include <errno.h>
#include <string.h>
#include <unistd.h>
#include <sys/types.h>
#include <sys/ptrace.h>
#include <mach/mach.h>

int main(int argc, char **argv) {
	setvbuf(stdout, NULL, _IONBF, 0);
	pid_t pid = atoi(argv[1]);
	int tpid_only = argc > 2;
	mach_port_t task = MACH_PORT_NULL;
	kern_return_t kr = task_for_pid(mach_task_self(), pid, &task);
	printf("RESULT task_for_pid(%d) uid=%d: kr=%d (%s)\n", pid, getuid(), kr, mach_error_string(kr));
	if (tpid_only) return 0;
	errno = 0;
	int r = ptrace(PT_ATTACHEXC, pid, 0, 0);
	printf("RESULT PT_ATTACHEXC(%d) uid=%d: r=%d errno=%d (%s)\n", pid, getuid(), r, errno, strerror(errno));
	if (r == 0) ptrace(PT_DETACH, pid, 0, 0);
	return 0;
}
