(git apply -R zz_all.patch) || exit 9
sed -i 's/^echo "=== with both.*/echo "=== as the tree is"; mid 60; exit 0/' zz_fourth.sh; bash zz_fourth.sh
