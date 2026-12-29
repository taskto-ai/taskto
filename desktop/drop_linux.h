#include <webkit2/webkit2.h>

void taskto_take_drops(WebKitWebView *view, const char *script, const char *page_script);
void taskto_hand_over(int pasted, const char *tree, const char *files, size_t size, int x, int y);
GPtrArray *taskto_local_paths(char **uris);
void taskto_take_pastes(WebKitWebView *view);
