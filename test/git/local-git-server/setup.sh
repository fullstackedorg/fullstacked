rm -rf /var/www/git
mkdir -p /var/www/git

mkrepo empty

mkrepo test
cd ~
git clone http://test:testing@0.0.0.0:80/test
cd test
echo "test file" > test.txt
git config --global user.email test@testing.com
git config --global user.name "test user"
git add .
git commit -m "test commit"
git push origin main

# a repository whose submodule has a relative url
mkrepo sub
mkrepo with-submodules
cd ~
rm -rf sub with-submodules
git clone http://test:testing@0.0.0.0:80/sub
cd sub
echo "sub file" > sub.txt
git add .
git commit -m "sub commit"
git push origin main
cd ~
git clone http://test:testing@0.0.0.0:80/with-submodules
cd with-submodules
git -c protocol.file.allow=always submodule add ../sub sub
git commit -m "add submodule"
git push origin main
