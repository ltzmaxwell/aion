use std::env;

struct TreeNode {
    val: i64,
    left: Option<Box<TreeNode>>,
    right: Option<Box<TreeNode>>,
}

fn make_tree(depth: i64, seed: i64) -> Box<TreeNode> {
    if depth <= 0 {
        return Box::new(TreeNode {
            val: seed,
            left: None,
            right: None,
        });
    }
    let l = Some(make_tree(depth - 1, seed.wrapping_mul(3).wrapping_add(1)));
    let r = Some(make_tree(depth - 1, seed.wrapping_mul(5).wrapping_add(2)));
    Box::new(TreeNode {
        val: seed,
        left: l,
        right: r,
    })
}

fn check_tree(n: &Option<Box<TreeNode>>) -> i64 {
    match n {
        None => 0,
        Some(node) => node
            .val
            .wrapping_add(check_tree(&node.left).wrapping_sub(check_tree(&node.right))),
    }
}

fn main() {
    let args: Vec<String> = env::args().collect();
    let mut rounds: i64 = 300;
    let mut depth: i64 = 11;
    if args.len() >= 2 && args[1] == "--smoke" {
        rounds = 15;
        depth = 8;
    }
    let mut acc: i64 = 0;
    for r in 0..rounds {
        let root = Some(make_tree(depth, r + 1));
        acc = acc.wrapping_add(check_tree(&root));
    }
    println!("CHECKSUM={}", acc);
}
