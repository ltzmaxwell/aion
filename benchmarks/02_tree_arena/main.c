#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef struct TreeNode {
    int64_t val;
    struct TreeNode* left;
    struct TreeNode* right;
} TreeNode;

static TreeNode* make_tree(int64_t depth, int64_t seed) {
    TreeNode* n = (TreeNode*)malloc(sizeof(TreeNode));
    n->val = seed;
    if (depth <= 0) {
        n->left = NULL;
        n->right = NULL;
        return n;
    }
    n->left = make_tree(depth - 1, (int64_t)((uint64_t)seed * 3ULL + 1ULL));
    n->right = make_tree(depth - 1, (int64_t)((uint64_t)seed * 5ULL + 2ULL));
    return n;
}

static int64_t check_tree(const TreeNode* n) {
    if (!n) return 0;
    uint64_t d = (uint64_t)check_tree(n->left) - (uint64_t)check_tree(n->right);
    return (int64_t)((uint64_t)n->val + d);
}

static void free_tree(TreeNode* n) {
    if (!n) return;
    free_tree(n->left);
    free_tree(n->right);
    free(n);
}

int main(int argc, char** argv) {
    int64_t rounds = 300, depth = 11;
    if (argc >= 2 && strcmp(argv[1], "--smoke") == 0) {
        rounds = 15;
        depth = 8;
    }
    uint64_t acc = 0;
    for (int64_t r = 0; r < rounds; r++) {
        TreeNode* root = make_tree(depth, r + 1);
        acc += (uint64_t)check_tree(root);
        free_tree(root);
    }
    printf("CHECKSUM=%lld\n", (long long)(int64_t)acc);
    return 0;
}
